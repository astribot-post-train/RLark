package rlarkctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

// robotReboot requests a whole-machine restart like the console does. It writes a one-shot label that the robot's node
// tuner acts on under its own safety checks, and only if the Node still matches the Station record and has no pending
// request.
func (o *options) robotReboot() *cobra.Command {
	var namespace string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "reboot <name>", Short: "Restart a robot's whole machine and wait until it has booted", Args: cobra.ExactArgs(1),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			ctx, name := cmd.Context(), args[0]
			robot, err := c.rebootable(ctx, name, namespace)
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, "Restart the whole machine "+name+": its driver stops, the arms come down, the power goes off, and it boots again. A Run that uses it is interrupted."); err != nil {
				return err
			}
			request := "ctl-" + uuid.NewString()[:13]
			// With the version that was checked: another change of the Node meanwhile makes it 409.
			if _, err := c.call(ctx, http.MethodPatch, robot.path, map[string]any{"metadata": map[string]any{
				"labels": map[string]string{"rlark.io/restart-request": request}, "resourceVersion": robot.version,
			}}); err != nil {
				return err
			}
			return c.watchRestart(cmd, robot, request, timeout)
		}),
	}
	namespaceFlag(cmd, &namespace)
	cmd.Flags().DurationVar(&timeout, "timeout", 8*time.Minute, "How long to watch it")
	return cmd
}

// checkedRobot is a Node, at path, that may be restarted: uid is its machine's, version the Node's when it was checked.
type checkedRobot struct{ path, uid, version string }

// rebootable reads the robot's Node: it has to be the machine of the Station record, with no restart under way.
func (c *client) rebootable(ctx context.Context, name, namespace string) (checkedRobot, error) {
	place, err := c.place(ctx, name, namespace, "")
	if err != nil {
		return checkedRobot{}, err
	}
	record, err := c.call(ctx, http.MethodGet, withQuery("/api/v1/station/stations/"+url.PathEscape(name), url.Values{"cluster_id": {place["@cluster"]}}), nil)
	if err != nil {
		return checkedRobot{}, err
	}
	path := withQuery(nodes+"/"+url.PathEscape(name), url.Values{"namespace": {place["@namespace"]}})
	node, err := c.call(ctx, http.MethodGet, path, nil)
	if err != nil {
		return checkedRobot{}, err
	}
	uid := text(record, "spec.nodeUID")
	if uid == "" || text(node, "status.kubernetesNodeUID") != uid {
		return checkedRobot{}, errors.New("the Node of that name is not the machine of the site's record: nothing was asked for")
	}
	if request := text(node, "metadata.labels[rlark.io/restart-request]"); request != "" {
		if phase, why := restartPhase(node, request); phase != "done" && phase != "failed" {
			return checkedRobot{}, fmt.Errorf("restart %s is not over (%s %s)", request, phase, why)
		}
	}
	return checkedRobot{path: path, uid: uid, version: text(node, "metadata.resourceVersion")}, nil
}

// watchRestart says each phase of the requested restart until it is done or failed.
func (c *client) watchRestart(cmd *cobra.Command, robot checkedRobot, request string, timeout time.Duration) error {
	last := ""
	return poll(cmd.Context(), timeout, func() (bool, error) {
		node, err := c.call(cmd.Context(), http.MethodGet, robot.path, nil)
		if err != nil {
			return false, unlessRetryable(err)
		}
		if text(node, "status.kubernetesNodeUID") != robot.uid {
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

// restartPhase reads a restart's phase from the Node's annotations (submitted, waiting, acting, done or failed) and why.
func restartPhase(node any, request string) (phase, why string) {
	record := decode([]byte(text(node, "metadata.annotations[rlark.io/restart-request-state]")))
	maintenance := decode([]byte(text(node, "metadata.annotations[rlark.io/maintenance]")))
	maintained := text(maintenance, "of") == "request "+request
	if maintained {
		why = text(maintenance, "why")
	}
	state := text(maintenance, "state")
	switch {
	case text(record, "profile") == request && text(record, "done") != "":
		return "done", "booted " + text(record, "done")
	case text(record, "profile") == request && text(record, "failed") != "":
		return "failed", text(record, "failed")
	case text(record, "profile") == request, maintained && (state == "lowering" || state == "acting"):
		return "acting", cmp.Or(why, text(record, "said"))
	case maintained && (state == "waiting" || state == "queued"):
		return "waiting", why
	}
	return "submitted", ""
}
