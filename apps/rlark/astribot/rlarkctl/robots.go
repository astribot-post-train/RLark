package rlarkctl

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/spf13/cobra"
)

// robotRef and robotResult are the Gateway's types for one robot in a batch request and its result.
type robotRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type robotResult struct {
	robotRef
	Status int    `json:"status"`
	Reason string `json:"reason"`
}

// batch sends one request for several robots and returns the robots the Gateway accepted.
func (c *client) batch(ctx context.Context, method, path string, body map[string]any, robots []robotRef) (done map[robotRef]bool, failed error) {
	body["robots"] = robots
	answer, err := c.call(ctx, method, crds+"robots/"+path, body)
	if err != nil {
		return nil, err
	}
	data, _ := json.Marshal(answer)
	var results []robotResult
	if err := json.Unmarshal(data, &results); err != nil {
		return nil, fmt.Errorf("the answer is not a list of robots: %w", err)
	}
	done = map[robotRef]bool{}
	for _, result := range results {
		if result.Status/100 == 2 {
			done[result.robotRef] = true
		} else {
			failed = errors.Join(failed, fmt.Errorf("%s: HTTP %d: %s", result.Name, result.Status, result.Reason))
		}
	}
	return done, failed
}

// robotNode returns the robot's row from a list of Nodes, or nil when it is missing.
func robotNode(rows []any, robot robotRef) any {
	rows, _ = selected(rows, []string{"metadata.name=" + robot.Name, "metadata.namespace=" + robot.Namespace})
	if len(rows) == 0 {
		return nil
	}
	return rows[0]
}

func say(cmd *cobra.Command, name, what string) {
	fmt.Fprintf(cmd.OutOrStdout(), "%s %s: %s\n", time.Now().Format(time.TimeOnly), name, what)
}

// robotStopMove stops home movements in one request. With --namespace it reads nothing first; otherwise it reads the
// Nodes to find each namespace, and a robot that is not found does not block the others.
func (o *options) robotStopMove(list operation) *cobra.Command {
	var namespace string
	cmd := &cobra.Command{
		Use: "stop-move <name...>", Short: "Stop home movements under way",
		Long: "Stop home movements under way.\n\nPOST " + crds + "robots/pose\nIt does not ask first: it only ends a movement, and at once.",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			targets, err := o.pick(cmd.Context(), c, list, url.Values{"namespace": {namespace}}, args)
			if err != nil {
				return err
			}
			var robots []robotRef
			var failed []error
			for _, target := range targets {
				in := cmp.Or(target.namespace, namespace)
				if in == "" {
					rows, err := c.rows(cmd.Context(), nodes)
					if err == nil {
						var node any
						node, err = nodeNamed(rows, target.name, "")
						in = text(node, "metadata.namespace")
					}
					if err != nil {
						failed = append(failed, err)
						continue
					}
				}
				robots = append(robots, robotRef{in, target.name})
			}
			if len(robots) == 0 {
				return errors.Join(failed...)
			}
			done, err := c.batch(cmd.Context(), http.MethodPost, "pose", map[string]any{"action": "stop"}, robots)
			for _, robot := range robots {
				if done[robot] {
					say(cmd, robot.Name, "stopped")
				}
			}
			if err != nil {
				failed = append(failed, fmt.Errorf("not confirmed, press the emergency stop: %w", err))
			}
			return errors.Join(failed...)
		},
	}
	o.selectFlag(cmd)
	namespaceFlag(cmd, &namespace)
	return cmd
}

func namespaceFlag(cmd *cobra.Command, namespace *string) {
	cmd.Flags().StringVar(namespace, "namespace", "", "The namespace of the Nodes (default: the Node's; needed for a name two clusters have)")
}
