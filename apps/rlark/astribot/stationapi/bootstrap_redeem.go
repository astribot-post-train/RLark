package stationapi

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

var awaitingController = nodeapi.RedeemAnswer{State: nodeapi.RedeemPending, Reason: "waiting for station-controller"}

// Redeem binds the code to the machine's key, and once station-controller has computed the machine's tunnel returns it
// with a fresh join token.
func (b *Bootstrap) Redeem(ctx context.Context, code, publicKey string) (nodeapi.RedeemAnswer, error) {
	admission, all, err := b.admission(ctx, code)
	if err != nil {
		return nodeapi.RedeemAnswer{}, err
	}
	if admission == nil {
		return nodeapi.RedeemAnswer{}, errUnknownCode
	}
	if nodeadmission.Retiring(admission) {
		return nodeapi.RedeemAnswer{}, errCodeRetired
	}
	switch admission.Spec.PublicKey {
	case "":
		return b.bind(ctx, admission, all, publicKey)
	case publicKey:
		return b.answerRedeemed(ctx, admission)
	default:
		return nodeapi.RedeemAnswer{}, errCodeOfAnother
	}
}

// answerRedeemed is what station-controller's status says of a code its machine has redeemed.
func (b *Bootstrap) answerRedeemed(ctx context.Context, admission *v1alpha1.NodeAdmission) (nodeapi.RedeemAnswer, error) {
	spec, status := admission.Spec, admission.Status
	// A status that has not seen this redemption yet is not an answer to it: a code given to a node for joining again
	// leaves the old "Joined" there until station-controller has answered.
	if status.ObservedGeneration != admission.Generation {
		return awaitingController, nil
	}
	if status.Phase == v1alpha1.NodeAdmissionJoined {
		return nodeapi.RedeemAnswer{}, errCodeJoined
	}
	if status.Config == "" || status.PublicKey != spec.PublicKey {
		return nodeapi.RedeemAnswer{State: nodeapi.RedeemPending, Reason: cmp.Or(status.Reason, awaitingController.Reason)}, nil
	}
	ready := nodeapi.RedeemAnswer{
		State: nodeapi.RedeemReady, Config: json.RawMessage(status.Config),
		AdmittedNode: nodeapi.AdmittedNode{ClusterID: spec.ClusterID, NodeName: admission.Name, TunnelAddress: status.Address},
	}
	if spec.ControlPlane != nil {
		controlPlane := nodeapi.NewControlPlane(*spec.ControlPlane)
		ready.ControlPlane = &controlPlane
		return ready, nil
	}
	return b.withJoinToken(ctx, admission, ready)
}

// withJoinToken completes the answer of a node that joins a cluster already there, once its site's registry cache
// is ready: a fresh join token, and the labels it declares.
func (b *Bootstrap) withJoinToken(
	ctx context.Context, admission *v1alpha1.NodeAdmission, ready nodeapi.RedeemAnswer,
) (nodeapi.RedeemAnswer, error) {
	clusterID := ready.ClusterID
	message, err := b.registryCachePending(ctx, clusterID)
	if err != nil {
		return nodeapi.RedeemAnswer{}, err
	}
	if message != "" {
		return nodeapi.RedeemAnswer{State: nodeapi.RedeemPending, Reason: message}, nil
	}
	cluster, err := b.joinable(ctx, clusterID)
	if err != nil {
		return nodeapi.RedeemAnswer{}, err
	}
	join, err := cluster.newJoinToken(ctx, admission.Name, b.Now())
	if err != nil {
		return nodeapi.RedeemAnswer{}, err
	}
	if ready.Labels, err = b.declareLabels(ctx, admission, clusterID); err != nil {
		return nodeapi.RedeemAnswer{}, err
	}
	if err := b.markJoinTokenIssued(ctx, admission); err != nil {
		return nodeapi.RedeemAnswer{}, err
	}
	ready.Join, ready.Taints = join, strings.Join(admission.Spec.Taints, ",")
	return ready, nil
}

// markJoinTokenIssued records where the join stands, for the admission to say where it stopped: the machine has
// what it joins its cluster with from now on.
func (b *Bootstrap) markJoinTokenIssued(ctx context.Context, admission *v1alpha1.NodeAdmission) error {
	if admission.Annotations[v1alpha1.JoinTokenIssuedAnnotation] >= stationidentity.Timestamp(admission.Spec.RedeemedAt) {
		return nil
	}
	metav1.SetMetaDataAnnotation(&admission.ObjectMeta, v1alpha1.JoinTokenIssuedAnnotation, b.Now().UTC().Format(time.RFC3339))
	if err := b.updateAdmission(ctx, admission); err != nil {
		return fmt.Errorf("record that the machine has its join token: %w", err)
	}
	return nil
}

// updateAdmission writes the admission; one that has changed since it was read is left as it is.
func (b *Bootstrap) updateAdmission(ctx context.Context, admission *v1alpha1.NodeAdmission) error {
	admissions := b.Management.Resource(stationidentity.NodeAdmissionGVR).Namespace(admission.Namespace)
	_, err := typedobject.Update(ctx, admissions, admission)
	if apierrors.IsConflict(err) {
		return nil
	}
	return err
}

// bind binds an unredeemed code to the machine's key, once its cluster can give the machine what it joins with: a refusal
// leaves the code as it was. (A control plane's cluster is there only once the machine is.)
func (b *Bootstrap) bind(
	ctx context.Context, admission *v1alpha1.NodeAdmission, all []v1alpha1.NodeAdmission, publicKey string,
) (nodeapi.RedeemAnswer, error) {
	now := metav1.NewTime(b.Now())
	if !now.Before(&admission.Spec.ExpiresAt) {
		return nodeapi.RedeemAnswer{}, errCodeExpired
	}
	if admission.Spec.ControlPlane == nil {
		if _, err := b.joinable(ctx, admission.Spec.ClusterID); err != nil {
			return nodeapi.RedeemAnswer{}, err
		}
	}
	cleared, err := b.reclaim(ctx, admission, all, publicKey)
	if err != nil {
		return nodeapi.RedeemAnswer{}, err
	}
	if len(cleared) > 0 {
		healed := fmt.Sprintf(msgSelfHealed, strings.Join(cleared, "、"))
		metav1.SetMetaDataAnnotation(&admission.ObjectMeta, v1alpha1.SelfHealedAnnotation, healed)
	}
	admission.Spec.PublicKey, admission.Spec.RedeemedAt = publicKey, &now
	if err := b.updateAdmission(ctx, admission); err != nil {
		return nodeapi.RedeemAnswer{}, fmt.Errorf("record the redeemed code: %w", err)
	}
	return awaitingController, nil
}

// reclaim deletes the admissions the machine of this key redeemed under other names and that never led to a node, and
// answers their names: until they go, the SiteNetwork has two members with one key and configures neither. An admission
// a node joined with, or is joining again with, is no attempt left behind, nor is a discovered machine's (Serial).
func (b *Bootstrap) reclaim(
	ctx context.Context, redeeming *v1alpha1.NodeAdmission, all []v1alpha1.NodeAdmission, publicKey string,
) ([]string, error) {
	var cleared []string
	for _, other := range all {
		itself := other.Namespace == redeeming.Namespace && other.Name == redeeming.Name
		joined := other.Status.Phase == v1alpha1.NodeAdmissionJoined || other.Status.RejoinsNodeUID != ""
		if itself || other.Spec.PublicKey != publicKey || joined || other.Spec.Serial != "" {
			continue
		}
		options := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &other.UID}}
		err := b.Management.Resource(stationidentity.NodeAdmissionGVR).Namespace(other.Namespace).Delete(ctx, other.Name, options)
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("clear the unfinished admission %s/%s of this machine: %w", other.Namespace, other.Name, err)
		}
		cleared = append(cleared, other.Spec.ClusterID+"/"+other.Name)
	}
	return cleared, nil
}

// registryCachePending says why a node of a site whose registry cache is still being filled waits: it would pull through
// the uplink what the cache is there to spare it. A cluster with no cache waits for none.
func (b *Bootstrap) registryCachePending(ctx context.Context, clusterID string) (string, error) {
	resource := b.Management.Resource(stationidentity.RLarkAddonGVR).Namespace(clusterID)
	addons, err := typedobject.List[rlarkv1alpha1.Addon](ctx, resource, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("list the Addons of %s: %w", clusterID, err)
	}
	for _, addon := range addons {
		status, ready := addon.Status, addon.Status.Phase == rlarkv1alpha1.AddonPhaseReady
		cache := addon.Spec.AddonName == "site-registry" && addon.Spec.Values["role"] == "cache"
		filled := ready && status.ObservedGeneration == addon.Generation
		if !cache || filled {
			continue
		}
		if status.Message != "" && !ready {
			return status.Message, nil
		}
		return "the site's registry cache " + addon.Name + " has not reported on its last change yet", nil
	}
	return "", nil
}

// declareLabels answers the node's labels as the installer takes them, those of a node RLark manages among them: the
// cluster's agents report only such nodes. A machine installed anew under a known name has a management Node already,
// whose agent would put the labels declared before back, so they are written there too.
func (b *Bootstrap) declareLabels(ctx context.Context, admission *v1alpha1.NodeAdmission, clusterID string) (string, error) {
	labels := map[string]string{}
	maps.Copy(labels, admission.Spec.Labels)
	labels["rlark.io/enabled"], labels["rlark.io/cluster-id"] = "true", clusterID
	if admission.Spec.Machine != nil && admission.Spec.Machine.Category == v1alpha1.MachineCategoryServer {
		labels[v1alpha1.MachineTypeLabel] = "server"
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"labels": labels}})
	// The admission stands in the cluster's agent namespace, where its management Nodes are.
	nodes := b.Management.Resource(stationidentity.RLarkNodeGVR).Namespace(admission.Namespace)
	_, err := nodes.Patch(ctx, admission.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("declare the labels on management Node %s/%s: %w", admission.Namespace, admission.Name, err)
	}
	pairs := make([]string, 0, len(labels))
	for key, value := range labels {
		pairs = append(pairs, key+"="+value)
	}
	sort.Strings(pairs)
	return strings.Join(pairs, ","), nil
}
