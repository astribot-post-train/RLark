package rlarkctl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	station "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/spf13/cobra"
)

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
	node, err := c.rebootable(cmd.Context(), name, namespace)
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
	body := object{"metadata": object{"labels": object{stations.RestartRequestLabel: request}, "resourceVersion": node.ResourceVersion}}
	if _, err := c.call(cmd.Context(), http.MethodPatch, nodeAddress(name, node.Namespace), body); err != nil {
		return err
	}
	return c.watchRestart(cmd, node, request, timeout)
}

// rebootable reads the robot's Node: it has to be the machine of the Station record, with no restart under way.
func (c *client) rebootable(ctx context.Context, name, namespace string) (rlark.Node, error) {
	at, err := c.place(ctx, name, namespace, "")
	if err != nil {
		return rlark.Node{}, err
	}
	address := withQuery("/api/v1/station/stations/"+url.PathEscape(name), url.Values{"cluster_id": {at.cluster}})
	record, err := read[station.NetworkEnrollment](ctx, c, address)
	if err != nil {
		return rlark.Node{}, err
	}
	node, err := c.node(ctx, name, at.namespace)
	if err != nil {
		return rlark.Node{}, err
	}
	uid := node.Status.KubernetesNodeUID
	if uid == "" || record.Spec.NodeUID != string(uid) {
		return rlark.Node{}, errors.New("the Node of that name is not the machine of the site's record: nothing was asked for")
	}
	if request, phase, why := stations.OutstandingRestart(&node); request != "" {
		return rlark.Node{}, fmt.Errorf("restart %s is not over (%s %s)", request, phase, why)
	}
	return node, nil
}

// watchRestart says each phase of the requested restart until it is done or failed.
func (c *client) watchRestart(cmd *cobra.Command, robot rlark.Node, request string, timeout time.Duration) error {
	last := ""
	return poll(cmd.Context(), timeout, func() (bool, error) {
		node, err := c.node(cmd.Context(), robot.Name, robot.Namespace)
		if err != nil {
			return false, unlessRetryable(err)
		}
		if node.Status.KubernetesNodeUID != robot.Status.KubernetesNodeUID {
			return false, errors.New("the Node of that name is another machine now")
		}
		phase, why := stations.RestartPhase(&node, request)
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
