package rlarkctl

import (
	"cmp"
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
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, name := cmd.Context(), args[0]
			c, err := o.client()
			if err != nil {
				return err
			}
			place, err := c.place(ctx, name, namespace, "")
			if err != nil {
				return err
			}
			path := withQuery(nodes+"/"+url.PathEscape(name), url.Values{"namespace": {place["@namespace"]}})
			record, err := c.call(ctx, http.MethodGet, withQuery("/api/v1/station/stations/"+url.PathEscape(name), url.Values{"cluster_id": {place["@cluster"]}}), nil)
			if err != nil {
				return err
			}
			node, err := c.call(ctx, http.MethodGet, path, nil)
			if err != nil {
				return err
			}
			uid := text(record, "spec.nodeUID")
			if uid == "" || text(node, "status.kubernetesNodeUID") != uid {
				return errors.New("the Node of that name is not the machine of the site's record: nothing was asked for")
			}
			if request := text(node, "metadata.labels[rlark.io/restart-request]"); request != "" {
				if phase, why := restartPhase(node, request); phase != "done" && phase != "failed" {
					return fmt.Errorf("restart %s is not over (%s %s)", request, phase, why)
				}
			}
			if err := o.confirm(cmd, "Restart the whole machine "+name+": its driver stops, the arms come down, the power goes off, and it boots again. A Run that uses it is interrupted."); err != nil {
				return err
			}
			request := "ctl-" + uuid.NewString()[:13]
			// With the version that was checked: another change of the Node meanwhile makes it 409.
			if _, err := c.call(ctx, http.MethodPatch, path, map[string]any{"metadata": map[string]any{
				"labels": map[string]string{"rlark.io/restart-request": request}, "resourceVersion": text(node, "metadata.resourceVersion"),
			}}); err != nil {
				return err
			}
			last := ""
			return poll(ctx, timeout, func() (bool, error) {
				node, err := c.call(ctx, http.MethodGet, path, nil)
				if err != nil {
					return false, unlessRetryable(err)
				}
				if text(node, "status.kubernetesNodeUID") != uid {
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
		},
	}
	namespaceFlag(cmd, &namespace)
	cmd.Flags().DurationVar(&timeout, "timeout", 8*time.Minute, "How long to watch it")
	return cmd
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
