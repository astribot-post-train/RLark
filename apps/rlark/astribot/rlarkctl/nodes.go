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

// nodeRemoval is what the flags of node remove say.
type nodeRemoval struct {
	cluster string
	noWait  bool
	timeout time.Duration
}

// nodeRemove removes nodes from their clusters like the console's dialog does.
func (o *options) nodeRemove(list operation) *cobra.Command {
	var flags nodeRemoval
	cmd := &cobra.Command{
		Use: "remove <name...>", Short: "Remove nodes from their clusters and wait: power off (a robot), drain, leave the tunnel, reset, delete",
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			return o.removeNodes(cmd, c, list, flags, args)
		}),
	}
	o.selectFlag(cmd)
	cmd.Flags().StringVar(&flags.cluster, "cluster-id", "", "The nodes' cluster (default: the Node's; needed for a name RLark has no Node of)")
	cmd.Flags().BoolVar(&flags.noWait, "no-wait", false, "Ask for it only")
	cmd.Flags().DurationVar(&flags.timeout, "timeout", 30*time.Minute, "How long each may take")
	return cmd
}

// removeNodes first says which pods will stop, and then removes the nodes by the UIDs that their Station records
// verified.
func (o *options) removeNodes(cmd *cobra.Command, c *client, list operation, flags nodeRemoval, args []string) error {
	ctx, listed := cmd.Context(), url.Values{}
	if flags.cluster != "" {
		namespace, err := c.clusterNamespace(ctx, flags.cluster)
		if err != nil {
			return err
		}
		listed.Set("namespace", namespace)
	}
	targets, err := o.pick(ctx, c, list, listed, args)
	if err != nil {
		return err
	}
	pods, err := readList[rlark.Pod](ctx, c, crds+"pods", nil, items)
	if err != nil {
		return err
	}
	var removals []removal
	question := "Remove:"
	for _, target := range targets {
		r, err := c.removalOf(ctx, target, flags.cluster)
		if err != nil {
			return err
		}
		removals = append(removals, r)
		question += r.describe(pods)
	}
	question += "\nA robot is powered off first (the arms come down); the machines are reset."
	if err := o.confirm(cmd, question); err != nil {
		return err
	}
	return inTurn(removals, func(r removal) error { return c.remove(cmd, r, flags) })
}

// removal is a node to remove: its name, namespace and cluster, and the UID its Station record verified ("" when none did).
type removal struct {
	picked
	cluster, uid string
}

// removalOf is the removal of a node of the cluster given or, without one, of the cluster its Node is in.
func (c *client) removalOf(ctx context.Context, target picked, clusterID string) (removal, error) {
	r := removal{picked: target, cluster: clusterID}
	var err error
	if clusterID != "" {
		r.namespace, err = c.clusterNamespace(ctx, clusterID)
	} else {
		var at place
		at, err = c.place(ctx, target.name, target.namespace, "")
		r.namespace, r.cluster = at.namespace, at.cluster
	}
	if err != nil {
		return removal{}, err
	}
	r.uid, err = c.verifiedUID(ctx, r)
	return r, err
}

// verifiedUID is the UID of the one Station record of the node that is neither retired nor in conflict; "" without one.
func (c *client) verifiedUID(ctx context.Context, r removal) (string, error) {
	ofCluster := url.Values{"cluster_id": {r.cluster}}
	records, err := readList[station.NetworkEnrollment](ctx, c, "/api/v1/station/stations", ofCluster, items)
	if err != nil {
		return "", err
	}
	records = slices.DeleteFunc(records, func(record station.NetworkEnrollment) bool {
		inConflict := record.Status.Node != nil && record.Status.Node.State == station.NodeStateConflict
		return record.Name != r.name || record.Namespace != r.namespace || record.Spec.Retired || inConflict
	})
	if len(records) != 1 {
		return "", nil
	}
	return records[0].Spec.NodeUID, nil
}

// describe names the node and the pods that its removal stops.
func (r removal) describe(pods []rlark.Pod) string {
	said := "\n  " + r.name + " of " + r.cluster
	if r.uid == "" {
		said += " (by its name: RLark has no verified instance of it)"
	}
	for _, pod := range pods {
		ended := pod.Status.Phase == rlark.PodPhaseSucceeded || pod.Status.Phase == rlark.PodPhaseFailed
		if pod.Status.Node == r.name && pod.Namespace == r.namespace && !ended {
			said += "\n    stops " + cmp.Or(pod.Spec.TaskName, pod.Name)
		}
	}
	return said
}

// remove asks the station-controller for the removal and, unless noWait, waits until it is done.
func (c *client) remove(cmd *cobra.Command, r removal, flags nodeRemoval) error {
	body := object{
		"action": station.NodeOperationRemove, "request_id": "remove-" + uuid.NewString(), "cluster_id": r.cluster, "node_name": r.name,
	}
	if r.uid != "" {
		body["node_uid"] = r.uid
	}
	answer, err := c.call(cmd.Context(), http.MethodPost, nodeOperations, body)
	if err != nil {
		return err
	}
	operation, err := recordOf(answer)
	if err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), r.name, operation.Name)
	if flags.noWait {
		return nil
	}
	return c.follow(cmd, *nodeOperated, nodeOperationAddress(operation.Name, r.cluster), operation, flags.timeout)
}

func nodeOperationAddress(name, cluster string) string {
	return withQuery(nodeOperations+"/"+url.PathEscape(name), url.Values{"cluster_id": {cluster}})
}
