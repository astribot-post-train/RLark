package rlarkctl

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/google/uuid"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	station "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/spf13/cobra"
)

// nodeRemove removes nodes from their clusters like the console's dialog does. It first lists the pods that will stop,
// and targets the node UID that the Station record verified.
func (o *options) nodeRemove(list operation) *cobra.Command {
	var clusterID string
	var noWait bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "remove <name...>", Short: "Remove nodes from their clusters and wait: power off (a robot), drain, leave the tunnel, reset, delete",
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			ctx := cmd.Context()
			listed := url.Values{}
			if clusterID != "" {
				namespace, err := c.clusterNamespace(ctx, clusterID)
				if err != nil {
					return err
				}
				listed.Set("namespace", namespace)
			}
			targets, err := o.pick(ctx, c, list, listed, args)
			if err != nil {
				return err
			}
			removals, described, err := c.removalsOf(ctx, targets, clusterID, listed.Get("namespace"))
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, "Remove:"+described+"\nA robot is powered off first (the arms come down); the machines are reset."); err != nil {
				return err
			}
			return inTurn(removals, func(r removal) error { return c.remove(cmd, r, noWait, timeout) })
		}),
	}
	o.selectFlag(cmd)
	cmd.Flags().StringVar(&clusterID, "cluster-id", "", "The nodes' cluster (default: the Node's; needed for a name RLark has no Node of)")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "Ask for it only")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "How long each may take")
	return cmd
}

// removal is a node to remove, with its cluster and the UID its Station record verified ("" when none did).
type removal struct {
	picked
	cluster, uid string
}

// removalsOf are the removals of the nodes, and a description of them all.
func (c *client) removalsOf(ctx context.Context, targets []picked, clusterID, namespace string) (removals []removal, described string, err error) {
	pods, err := readList[rlark.Pod](ctx, c, crds+"pods", nil, items)
	if err != nil {
		return nil, "", err
	}
	for _, target := range targets {
		r := removal{picked: target, cluster: clusterID}
		if clusterID == "" {
			at, err := c.place(ctx, target.name, target.namespace, "")
			if err != nil {
				return nil, "", err
			}
			r.cluster, namespace = at.cluster, at.namespace
		}
		if r.uid, err = c.verifiedUID(ctx, r, namespace); err != nil {
			return nil, "", err
		}
		removals = append(removals, r)
		described += r.describe(pods, namespace)
	}
	return removals, described, nil
}

// verifiedUID is the UID of the one Station record of the node that is neither retired nor in conflict; "" without one.
func (c *client) verifiedUID(ctx context.Context, r removal, namespace string) (string, error) {
	records, err := readList[station.NetworkEnrollment](ctx, c, "/api/v1/station/stations", url.Values{"cluster_id": {r.cluster}}, items)
	if err != nil {
		return "", err
	}
	records = slices.DeleteFunc(records, func(record station.NetworkEnrollment) bool {
		inConflict := record.Status.Node != nil && record.Status.Node.State == station.NodeStateConflict
		return record.Name != r.name || record.Namespace != namespace || record.Spec.Retired || inConflict
	})
	if len(records) != 1 {
		return "", nil
	}
	return records[0].Spec.NodeUID, nil
}

// describe names the node and the pods that its removal stops.
func (r removal) describe(pods []rlark.Pod, namespace string) string {
	said := "\n  " + r.name + " of " + r.cluster
	if r.uid == "" {
		said += " (by its name: RLark has no verified instance of it)"
	}
	for _, pod := range pods {
		ended := pod.Status.Phase == rlark.PodPhaseSucceeded || pod.Status.Phase == rlark.PodPhaseFailed
		if pod.Status.Node == r.name && pod.Namespace == namespace && !ended {
			said += "\n    stops " + cmp.Or(pod.Spec.TaskName, pod.Name)
		}
	}
	return said
}

// remove asks the station-controller for the removal and, unless noWait, waits until it is done.
func (c *client) remove(cmd *cobra.Command, r removal, noWait bool, timeout time.Duration) error {
	body := map[string]string{"cluster_id": r.cluster, "request_id": "remove-" + uuid.NewString(), "action": "Remove", "node_name": r.name}
	if r.uid != "" {
		body["node_uid"] = r.uid
	}
	operation, err := c.call(cmd.Context(), http.MethodPost, "/api/v1/station/node-operations", body)
	if err != nil {
		return err
	}
	name := text(operation, "metadata.name")
	fmt.Fprintln(cmd.OutOrStdout(), r.name, name)
	if noWait {
		return nil
	}
	path := withQuery("/api/v1/station/node-operations/"+url.PathEscape(name), url.Values{"cluster_id": {r.cluster}})
	return c.follow(cmd, waitFor{field: "status.phase", done: succeeded, failed: nodeOpFailed}, path, nil, timeout)
}
