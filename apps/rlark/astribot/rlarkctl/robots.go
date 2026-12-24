package rlarkctl

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/robotbatch"
	"github.com/spf13/cobra"
)

// batch sends one request for several robots and returns the robots the Gateway accepted.
func (c *client) batch(
	ctx context.Context, method, path string, body object, robots []robotbatch.Ref,
) (done map[robotbatch.Ref]bool, failed error) {
	body["robots"] = robots
	data, err := c.fetch(ctx, method, crds+"robots/"+path, body)
	if err != nil {
		return nil, err
	}
	var results []robotbatch.Result
	if err := json.Unmarshal(data, &results); err != nil {
		return nil, fmt.Errorf("the answer is not a list of robots: %w", err)
	}
	done = map[robotbatch.Ref]bool{}
	for _, result := range results {
		if result.Status/100 == 2 {
			done[result.Ref] = true
		} else {
			failed = errors.Join(failed, fmt.Errorf("%s: HTTP %d: %s", result.Name, result.Status, result.Reason))
		}
	}
	return done, failed
}

// robotNode returns the robot's Node from a list of them, or an empty one, which reports nothing, when it is missing.
func robotNode(listed []rlark.Node, robot robotbatch.Ref) rlark.Node {
	at := slices.IndexFunc(listed, func(node rlark.Node) bool {
		return node.Name == robot.Name && node.Namespace == robot.Namespace
	})
	if at < 0 {
		return rlark.Node{}
	}
	return listed[at]
}

func say(cmd *cobra.Command, name, what string) {
	fmt.Fprintf(cmd.OutOrStdout(), "%s %s: %s\n", time.Now().Format(time.TimeOnly), name, what)
}

func (o *options) robotStopMove(list operation) *cobra.Command {
	var namespace string
	cmd := &cobra.Command{
		Use: "stop-move <name...>", Short: "Stop home movements under way",
		Long: "Stop home movements under way.\n\nPOST " + crds + "robots/pose\nIt does not ask first: it only ends a movement, and at once.",
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			targets, err := o.pick(cmd.Context(), c, list, url.Values{"namespace": {namespace}}, args)
			if err != nil {
				return err
			}
			return c.stopMove(cmd, targets, namespace)
		}),
	}
	o.selectFlag(cmd)
	namespaceFlag(cmd, &namespace)
	return cmd
}

// stopMove stops home movements in one request. With a namespace it reads nothing first; otherwise it reads the Nodes to
// find each one's, and a robot that is not found does not block the others.
func (c *client) stopMove(cmd *cobra.Command, targets []picked, namespace string) error {
	robots, failed := robotRefs(targets, func(target picked) (string, error) {
		if known := cmp.Or(namespace, target.namespace); known != "" {
			return known, nil
		}
		listed, err := c.knownNodes(cmd.Context())
		if err != nil {
			return "", err
		}
		node, err := nodeNamed(listed, target.name, "")
		return node.Namespace, err
	})
	if len(robots) == 0 {
		return failed
	}
	done, err := c.batch(cmd.Context(), http.MethodPost, "pose", object{"action": "stop"}, robots)
	for _, robot := range robots {
		if done[robot] {
			say(cmd, robot.Name, "stopped")
		}
	}
	if err != nil {
		failed = errors.Join(failed, fmt.Errorf("not confirmed, press the emergency stop: %w", err))
	}
	return failed
}

// robotRefs are the targets by the namespaces that namespaceOf finds; those it does not find are the errors, and do not
// keep the others from being acted on.
func robotRefs(targets []picked, namespaceOf func(picked) (string, error)) (robots []robotbatch.Ref, failed error) {
	for _, target := range targets {
		namespace, err := namespaceOf(target)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		robots = append(robots, robotbatch.Ref{Namespace: namespace, Name: target.name})
	}
	return robots, failed
}

func namespaceFlag(cmd *cobra.Command, namespace *string) {
	cmd.Flags().StringVar(namespace, "namespace", "", "The namespace of the Nodes (default: the Node's; needed for a name two clusters have)")
}
