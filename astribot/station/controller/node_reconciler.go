package controller

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	// DefaultOfflineAfter is the heartbeat freshness window in the API contract.
	DefaultOfflineAfter = 90 * time.Second
	// rebootMargin is how much later a reported boot time must be to count as a reboot.
	rebootMargin = 30 * time.Second
)

// SelfHealedAnnotation is, on a NodeAdmission, what RLark found of the
// machine's earlier attempt or earlier node and put right by itself, as the
// console shows it. Station API writes it too.
const SelfHealedAnnotation = "station.rlark.io/self-healed"

// NodeReconciler writes status.node of a NetworkEnrollment from the report
// station-api stored in status.observation, and passes the record to another
// Node of the name when an admission let that Node in.
type NodeReconciler struct {
	Client    client.Client
	Reader    client.Reader
	Readiness NodeReadiness
	Now       func() time.Time
}

func (r *NodeReconciler) SetupWithManager(mgr manager.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).Named("node").
		For(&stationv1alpha1.NetworkEnrollment{}, builder.WithPredicates(predicate.Funcs{
			// The network's answer and this reconciler's own block change nothing here.
			UpdateFunc: func(e event.UpdateEvent) bool {
				before, after := e.ObjectOld.(*stationv1alpha1.NetworkEnrollment), e.ObjectNew.(*stationv1alpha1.NetworkEnrollment)
				return before.Generation != after.Generation || !reflect.DeepEqual(before.Status.Observation, after.Status.Observation)
			},
		})).
		WithOptions(controller.Options{MaxConcurrentReconciles: 128}).
		Complete(r)
}

func (r *NodeReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	enrollment := &stationv1alpha1.NetworkEnrollment{}
	if err := r.Reader.Get(ctx, req.NamespacedName, enrollment); apierrors.IsNotFound(err) {
		return reconcile.Result{}, nil
	} else if err != nil {
		return reconcile.Result{}, fmt.Errorf("read NetworkEnrollment: %w", err)
	}
	observation := enrollment.Status.Observation
	if observation == nil {
		return reconcile.Result{}, nil
	}
	now := r.Now().UTC()
	node := &stationv1alpha1.NetworkEnrollmentNode{}
	if enrollment.Status.Node != nil {
		node = enrollment.Status.Node.DeepCopy()
	}
	if observation.NodeUID != enrollment.Spec.NodeUID || enrollment.Spec.Retired {
		return reconcile.Result{}, r.otherNode(ctx, enrollment, node, now)
	}

	age := now.Sub(observation.ReportedAt.Time)
	fresh := age >= 0 && age < DefaultOfflineAfter
	noteReport(node, observation, now, fresh)
	verified, err := r.verifiedConditions(ctx, enrollment, fresh)
	if err != nil {
		return reconcile.Result{}, err
	}
	for _, condition := range verified {
		setNodeCondition(node, now, condition)
	}
	if err := r.patchNode(ctx, enrollment, node); err != nil {
		return reconcile.Result{}, err
	}
	if fresh {
		return reconcile.Result{RequeueAfter: DefaultOfflineAfter - age}, nil
	}
	return reconcile.Result{}, nil
}

// noteReport keeps what the node's latest report says by itself: that it is there, since when, and that it is the record's.
func noteReport(node *stationv1alpha1.NetworkEnrollmentNode, observation *stationv1alpha1.NodeObservation, now time.Time, fresh bool) {
	node.State = stationv1alpha1.NodeStateOffline
	observed := nodeCondition("Observed", metav1.ConditionFalse, "HeartbeatExpired", "last authenticated observation is outside the freshness window")
	if fresh {
		node.State = stationv1alpha1.NodeStateBound
		observed = nodeCondition("Observed", metav1.ConditionTrue, "HeartbeatFresh", "a fresh authenticated observation is available")
	}
	setNodeCondition(node, now, observed)
	reported := observation.ReportedAt.Rfc3339Copy()
	node.LastSeenTime = &reported
	noteBoot(node, observation, now)
	setNodeCondition(node, now, nodeCondition("IdentityMatched", metav1.ConditionTrue, "NodeUIDMatched", "the reporting Node is the one this record is of"))
}

// verifiedConditions hold the report against what others know of the node: its peers, RLark and its admission.
func (r *NodeReconciler) verifiedConditions(ctx context.Context, enrollment *stationv1alpha1.NetworkEnrollment, fresh bool) ([]metav1.Condition, error) {
	network, err := r.networkCondition(ctx, enrollment.Status.Observation)
	if err != nil {
		return nil, err
	}
	linked, err := r.linkedCondition(ctx, enrollment)
	if err != nil {
		return nil, err
	}
	admission, err := r.admissionOf(ctx, enrollment)
	if err != nil {
		return nil, err
	}
	identity, err := machineIdentityCondition(ctx, r.Reader, admission, enrollment.Status.Observation, fresh)
	if err != nil {
		return nil, fmt.Errorf("compare observed machine identity: %w", err)
	}
	return []metav1.Condition{network, linked, identity}, nil
}

// linkedCondition says whether RLark has the node, and as Ready.
func (r *NodeReconciler) linkedCondition(ctx context.Context, enrollment *stationv1alpha1.NetworkEnrollment) (metav1.Condition, error) {
	ready, err := r.Readiness.Ready(ctx, enrollment.Namespace, enrollment.Name)
	if err != nil {
		return metav1.Condition{}, fmt.Errorf("read RLark Node readiness: %w", err)
	}
	if !ready {
		return nodeCondition("RLarkLinked", metav1.ConditionFalse, "NodeNotReady", "the corresponding RLark Node is missing or not Ready"), nil
	}
	return nodeCondition("RLarkLinked", metav1.ConditionTrue, "NodeReady", "the corresponding RLark Node is Ready"), nil
}

// admissionOf is the NodeAdmission of the enrollment's name, nil when it has none.
func (r *NodeReconciler) admissionOf(ctx context.Context, enrollment *stationv1alpha1.NetworkEnrollment) (*stationv1alpha1.NodeAdmission, error) {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := r.Reader.Get(ctx, client.ObjectKeyFromObject(enrollment), admission); apierrors.IsNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("read NodeAdmission %s: %w", enrollment.Name, err)
	}
	return admission, nil
}

// networkCondition is what the node's probes of its peers say of its tunnel;
// a peer that is offline itself does not count against it.
func (r *NodeReconciler) networkCondition(ctx context.Context, observation *stationv1alpha1.NodeObservation) (metav1.Condition, error) {
	if len(observation.Probes) == 0 {
		return nodeCondition("NetworkVerified", metav1.ConditionUnknown, "NoProbeResults", "no network probes were reported"), nil
	}
	var failed []string
	for _, probe := range observation.Probes {
		if !probe.OK {
			failed = append(failed, probe.Target)
		}
	}
	unreachable, err := r.livePeers(ctx, failed)
	if err != nil {
		return metav1.Condition{}, err
	}
	probed, reached := len(observation.Probes), len(observation.Probes)-len(failed)
	if len(unreachable) > 0 {
		return nodeCondition("NetworkVerified", metav1.ConditionFalse, "ProbeFailed", fmt.Sprintf(
			"reached %d of %d peers through the tunnel; no reply from %d that are online: %s",
			reached, probed, len(unreachable), strings.Join(unreachable[:min(5, len(unreachable))], ", "))), nil
	}
	return nodeCondition("NetworkVerified", metav1.ConditionTrue, "AllLivePeersReached", fmt.Sprintf(
		"reached %d of %d peers through the tunnel; the other %d are offline themselves", reached, probed, len(failed))), nil
}

// noteBoot keeps the node's boot time, and counts a reboot when it moved on.
func noteBoot(node *stationv1alpha1.NetworkEnrollmentNode, observation *stationv1alpha1.NodeObservation, now time.Time) {
	if observation.BootTime == nil {
		return
	}
	// A restart shorter than the heartbeat window never shows as Offline;
	// the boot time is what records it. The margin absorbs the kernel
	// recomputing its boot time when the clock is stepped.
	if before := node.BootTime; before != nil && observation.BootTime.Time.After(before.Time.Add(rebootMargin)) {
		node.Reboots++
		setNodeCondition(node, now, nodeCondition("Rebooted", metav1.ConditionTrue, "BootTimeChanged", fmt.Sprintf(
			"booted at %s; the boot before was at %s", observation.BootTime.UTC().Format(time.RFC3339), before.UTC().Format(time.RFC3339))))
	}
	booted := observation.BootTime.Rfc3339Copy()
	node.BootTime = &booted
}

// otherNode answers a report from a Node the record is not of: station-api
// verified the name with another UID, or the record's node was removed
// (retired). A machine an administrator admitted under the name since the
// record's node was last seen (its NodeAdmission was redeemed after) is the
// node the name stands for now, and the record passes to it. So does a Node of
// the record's own machine (same systemUUID): only join credentials put a Node
// in the cluster, so it is that machine joined again (reinstalled, or its Node
// re-created). Another machine no admission let in is left to an administrator.
func (r *NodeReconciler) otherNode(ctx context.Context, enrollment *stationv1alpha1.NetworkEnrollment, node *stationv1alpha1.NetworkEnrollmentNode, now time.Time) error {
	observation := enrollment.Status.Observation
	admission, err := r.admissionOf(ctx, enrollment)
	if err != nil {
		return err
	}
	admitted := admission != nil && (tookOver(enrollment, admission) || redeemedSince(admission, node.LastSeenTime))
	rejoined := !enrollment.Spec.Retired && enrollment.Spec.SystemUUID != "" && observation.SystemUUID == enrollment.Spec.SystemUUID
	if !admitted && !rejoined {
		refuseNode(node, enrollment, now)
		return r.patchNode(ctx, enrollment, node)
	}
	if admission != nil {
		if err := r.noteHealed(ctx, enrollment, admission); err != nil {
			return err
		}
	}
	replaced := nodeCondition("Replaced", metav1.ConditionTrue, "SameMachine", fmt.Sprintf(
		"Node UID %s took the record over from UID %s: the same machine (systemUUID %s) joined again",
		observation.NodeUID, enrollment.Spec.NodeUID, observation.SystemUUID))
	if admitted {
		replaced = nodeCondition("Replaced", metav1.ConditionTrue, "AdmittedAgain", fmt.Sprintf(
			"Node UID %s took the record over from UID %s by the admission redeemed at %s",
			observation.NodeUID, enrollment.Spec.NodeUID, admission.Spec.RedeemedAt.UTC().Format(time.RFC3339)))
	}
	return r.passRecord(ctx, enrollment, replaced, now)
}

// refuseNode says on the record that the reporting Node is not let in under its name.
func refuseNode(node *stationv1alpha1.NetworkEnrollmentNode, enrollment *stationv1alpha1.NetworkEnrollment, now time.Time) {
	node.State = stationv1alpha1.NodeStateRetired
	reporting, recorded := enrollment.Status.Observation.NodeUID, enrollment.Spec.NodeUID
	if reporting == recorded {
		return
	}
	node.State = stationv1alpha1.NodeStateConflict
	setNodeCondition(node, now, nodeCondition("IdentityMatched", metav1.ConditionFalse, "NodeUIDChanged", fmt.Sprintf(
		"Node %s now has UID %s, the record is of UID %s, and no admission let a machine in under the name since: delete this node record in the console and the node registers again as a new machine",
		enrollment.Name, reporting, recorded)))
}

// passRecord makes the record the reporting Node's. Its block starts over
// before its spec names the new Node: a pass that stops in between finds the
// same admission and does it again.
func (r *NodeReconciler) passRecord(ctx context.Context, enrollment *stationv1alpha1.NetworkEnrollment, replaced metav1.Condition, now time.Time) error {
	observation, passed := enrollment.Status.Observation, &stationv1alpha1.NetworkEnrollmentNode{}
	setNodeCondition(passed, now, replaced)
	if err := r.patchNode(ctx, enrollment, passed); err != nil {
		return err
	}
	// The spec change reconciles the name again, as this Node's.
	base := enrollment.DeepCopy()
	enrollment.Spec.NodeUID, enrollment.Spec.SystemUUID, enrollment.Spec.Retired = observation.NodeUID, observation.SystemUUID, false
	// Who holds a robot is written again by what reports for it (HeldRobotReconciler).
	delete(enrollment.Labels, RobotHolderLabel)
	if err := r.Client.Patch(ctx, enrollment, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("pass NetworkEnrollment %s to Node UID %s: %w", enrollment.Name, observation.NodeUID, err)
	}
	return nil
}

// redeemedSince says whether a machine redeemed the admission after the
// record's node was last seen.
func redeemedSince(admission *stationv1alpha1.NodeAdmission, lastSeen *metav1.Time) bool {
	return admission.Spec.RedeemedAt != nil && (lastSeen == nil || admission.Spec.RedeemedAt.After(lastSeen.Time))
}

// tookOver says whether RLark took the robot over from its vendor. It
// registers with the components it kept, no code redeemed anew: its record was
// the held robot's, and who holds it now is on its admission.
func tookOver(enrollment *stationv1alpha1.NetworkEnrollment, admission *stationv1alpha1.NodeAdmission) bool {
	changedHands := enrollment.Labels[RobotHolderLabel] == RobotHeldVendor && admission.Spec.Labels[RobotHolderLabel] == RobotHeldRLark
	return changedHands && admission.Spec.PublicKey == enrollment.Spec.PublicKey && admission.Spec.RedeemedAt != nil
}

// noteHealed says on the admission that the record passes to the Node that
// joined. The note starts with a code the console shows in its language.
func (r *NodeReconciler) noteHealed(ctx context.Context, enrollment *stationv1alpha1.NetworkEnrollment, admission *stationv1alpha1.NodeAdmission) error {
	name, reporting := enrollment.Name, enrollment.Status.Observation.NodeUID
	healed := fmt.Sprintf("RecordRestored: node %s joined again as the same Node after its removal; its station node record is restored", name)
	if reporting != enrollment.Spec.NodeUID {
		healed = fmt.Sprintf(
			"RecordPassedOn: the station node record of %s was of Node UID %s, which is no longer in the cluster; it passed to the Node that joined, UID %s",
			name, enrollment.Spec.NodeUID, reporting)
	}
	if admission.Annotations[SelfHealedAnnotation] == healed {
		return nil
	}
	noted := admission.DeepCopy()
	metav1.SetMetaDataAnnotation(&noted.ObjectMeta, SelfHealedAnnotation, healed)
	if err := r.Client.Patch(ctx, noted, client.MergeFrom(admission)); err != nil {
		return fmt.Errorf("note on NodeAdmission %s what was put right: %w", name, err)
	}
	return nil
}

func (r *NodeReconciler) patchNode(ctx context.Context, enrollment *stationv1alpha1.NetworkEnrollment, node *stationv1alpha1.NetworkEnrollmentNode) error {
	if reflect.DeepEqual(enrollment.Status.Node, node) {
		return nil
	}
	base := enrollment.DeepCopy()
	enrollment.Status.Node = node
	if err := r.Client.Status().Patch(ctx, enrollment, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch the node status of NetworkEnrollment %s: %w", enrollment.Name, err)
	}
	return nil
}

func nodeCondition(kind string, status metav1.ConditionStatus, reason, message string) metav1.Condition {
	return metav1.Condition{Type: kind, Status: status, Reason: reason, Message: message}
}

func setNodeCondition(node *stationv1alpha1.NetworkEnrollmentNode, now time.Time, condition metav1.Condition) {
	condition.LastTransitionTime = metav1.NewTime(now)
	apimeta.SetStatusCondition(&node.Conditions, condition)
}

// nodeState is the state the node reconciler gave an enrollment's node.
func nodeState(enrollment *stationv1alpha1.NetworkEnrollment) stationv1alpha1.NodeState {
	if enrollment.Status.Node == nil {
		return ""
	}
	return enrollment.Status.Node.State
}

// livePeers returns the probe targets that failed although the peer is online
// by its own heartbeat. A node is not unverified because a peer is switched
// off, or has not come up yet (a machine whose admission put it in the
// tunnel before it reported).
func (r *NodeReconciler) livePeers(ctx context.Context, failed []string) ([]string, error) {
	if len(failed) == 0 {
		return nil, nil
	}
	var enrollments stationv1alpha1.NetworkEnrollmentList
	if err := r.Client.List(ctx, &enrollments); err != nil {
		return nil, fmt.Errorf("list NetworkEnrollments for probe targets: %w", err)
	}
	online := map[string]bool{}
	for i := range enrollments.Items {
		enrollment := &enrollments.Items[i]
		if enrollment.Labels[RobotHolderLabel] == RobotHeldVendor {
			continue // a robot its vendor holds runs no agent that would answer a probe
		}
		if enrollment.Status.TunnelAddress != "" && nodeState(enrollment) == stationv1alpha1.NodeStateBound {
			online[enrollment.Status.TunnelAddress] = true
		}
	}
	var live []string
	for _, target := range failed {
		if online[target] {
			live = append(live, target)
		}
	}
	return live, nil
}
