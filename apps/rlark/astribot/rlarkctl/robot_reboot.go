package rlarkctl

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	station "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/types"
)

const restartRequestLabel = "rlark.io/restart-request"

func (o *options) robotReboot() *cobra.Command {
	var namespace string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "reboot <name>", Short: "Restart a robot's whole machine and wait until it has booted", Args: cobra.ExactArgs(1),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			return o.reboot(cmd, c, args[0], namespace, timeout)
		}),
	}
	namespaceFlag(cmd, &namespace)
	cmd.Flags().DurationVar(&timeout, "timeout", 8*time.Minute, "How long to watch it")
	return cmd
}

// reboot requests a whole-machine restart like the console does. It writes a one-shot label that the robot's node tuner
// acts on under its own safety checks, and only if the Node still matches the Station record and has no pending request.
func (o *options) reboot(cmd *cobra.Command, c *client, name, namespace string, timeout time.Duration) error {
	robot, err := c.rebootable(cmd.Context(), name, namespace)
	if err != nil {
		return err
	}
	question := "Restart the whole machine " + name + ": its driver stops, the arms come down, the power goes off, " +
		"and it boots again. A Run that uses it is interrupted."
	if err := o.confirm(cmd, question); err != nil {
		return err
	}
	request := "ctl-" + uuid.NewString()[:13]
	// With the version that was checked: another change of the Node meanwhile makes it 409.
	body := object{"metadata": object{"labels": object{restartRequestLabel: request}, "resourceVersion": robot.version}}
	if _, err := c.call(cmd.Context(), http.MethodPatch, nodeAddress(name, robot.namespace), body); err != nil {
		return err
	}
	return c.watchRestart(cmd, robot, request, timeout)
}

// checkedRobot is a Node that may be restarted: uid is its machine's, version the Node's when it was checked.
type checkedRobot struct {
	name, namespace string
	uid             types.UID
	version         string
}

// rebootable reads the robot's Node: it has to be the machine of the Station record, with no restart under way.
func (c *client) rebootable(ctx context.Context, name, namespace string) (checkedRobot, error) {
	at, err := c.place(ctx, name, namespace, "")
	if err != nil {
		return checkedRobot{}, err
	}
	address := withQuery("/api/v1/station/stations/"+url.PathEscape(name), url.Values{"cluster_id": {at.cluster}})
	record, err := read[station.NetworkEnrollment](ctx, c, address)
	if err != nil {
		return checkedRobot{}, err
	}
	node, err := c.node(ctx, name, at.namespace)
	if err != nil {
		return checkedRobot{}, err
	}
	uid := node.Status.KubernetesNodeUID
	if uid == "" || record.Spec.NodeUID != string(uid) {
		return checkedRobot{}, errors.New("the Node of that name is not the machine of the site's record: nothing was asked for")
	}
	if request := node.Labels[restartRequestLabel]; request != "" {
		if phase, why := restartPhase(node, request); phase != "done" && phase != "failed" {
			return checkedRobot{}, fmt.Errorf("restart %s is not over (%s %s)", request, phase, why)
		}
	}
	return checkedRobot{name: name, namespace: at.namespace, uid: uid, version: node.ResourceVersion}, nil
}

// watchRestart says each phase of the requested restart until it is done or failed.
func (c *client) watchRestart(cmd *cobra.Command, robot checkedRobot, request string, timeout time.Duration) error {
	last := ""
	return poll(cmd.Context(), timeout, func() (bool, error) {
		node, err := c.node(cmd.Context(), robot.name, robot.namespace)
		if err != nil {
			return false, unlessRetryable(err)
		}
		if node.Status.KubernetesNodeUID != robot.uid {
			return false, errors.New("the Node of that name is another machine now")
		}
		phase, why := restartPhase(node, request)
		if said := strings.TrimSpace(phase + " " + why); said != last {
			last = said
			fmt.Fprintln(cmd.OutOrStdout(), time.Now().Format(time.TimeOnly), request, said)
		}
		if phase == "failed" {
			return false, errors.New("the restart failed")
		}
		return phase == "done", nil
	})
}

// restartPhase reads a restart's phase from what the node tuner wrote on the Node (submitted, waiting, acting, done or
// failed) and why.
func restartPhase(node rlark.Node, request string) (phase, why string) {
	var record struct{ Profile, Said, Done, Failed string }
	_ = json.Unmarshal([]byte(node.Annotations["rlark.io/restart-request-state"]), &record)
	if record.Profile == request {
		switch {
		case record.Done != "":
			return "done", "booted " + record.Done
		case record.Failed != "":
			return "failed", record.Failed
		}
	}
	var maintenance struct{ Of, State, Why string }
	_ = json.Unmarshal([]byte(node.Annotations["rlark.io/maintenance"]), &maintenance)
	if maintenance.Of != "request "+request { // it is of other work
		maintenance.State, maintenance.Why = "", ""
	}
	switch {
	case record.Profile == request, maintenance.State == "lowering", maintenance.State == "acting":
		return "acting", cmp.Or(maintenance.Why, record.Said)
	case maintenance.State == "waiting", maintenance.State == "queued":
		return "waiting", maintenance.Why
	}
	return "submitted", ""
}
