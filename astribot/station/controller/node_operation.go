package controller

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// NodeOperationExecutor must observe the requested effect before taking action.
// It returns done only after the effect has been independently verified.
type NodeOperationExecutor interface {
	Execute(context.Context, *stationv1alpha1.NodeOperation, string) (done bool, nodeUID string, err error)
}

type NodeOperationReconciler struct {
	client        client.Client
	reader        client.Reader
	registrations ClusterResolver
	executor      NodeOperationExecutor
	// Concurrency is how many operations run at a time: each is its own machine.
	Concurrency int
	// unanswered is, by operation UID, since when the member API has not answered its verification.
	unanswered sync.Map
}

func NewNodeOperationReconciler(writer client.Client, reader client.Reader, registrations ClusterResolver, executor NodeOperationExecutor) *NodeOperationReconciler {
	return &NodeOperationReconciler{client: writer, reader: reader, registrations: registrations, executor: executor, Concurrency: 1}
}

// verifyPatience is how long a verification looks again while the member API does not answer: a takeover whose robot is
// installed already is not given up for one request that was lost.
const verifyPatience = 5 * time.Minute

// handoverPoll is how often a change of hands looks again: people wait for it.
const handoverPoll = 500 * time.Millisecond

// The stages of the operations, as a NodeOperation's status names them.
const (
	stagePreflight          = "Preflight"
	stageUplink             = "Uplink"
	stagePush               = "Push"
	stageInstall            = "Install"
	stageVerifyNode         = "VerifyNode"
	stageVerifyRLark        = "VerifyRLark"
	stageVerifyAddons       = "VerifyAddons"
	stageRotateEntryHostKey = "RotateEntryHostKey"

	stagePowerOff      = "PowerOff"
	stageDrain         = "Drain"
	stageRemovePeer    = "RemovePeer"
	stageReset         = "Reset"
	stageDeleteNode    = "DeleteNode"
	stageVerifyRemoval = "VerifyRemoval"

	// The change of a robot's hands (handover.go).
	stageIdle        = "Idle"
	stageResume      = "Resume"
	stageDeclare     = "Declare"
	stageSettle      = "Settle"
	stageSchedulable = "Schedulable"
	stagePark        = "Park"
	stageHold        = "Hold"
)

// verifyStages only read the member API and what RLark has of the node.
var verifyStages = []string{stageVerifyNode, stageVerifyRLark}

var nodeOperationStages = map[string][]string{
	"Join":   installerStages,
	"Remove": {stagePreflight, stagePowerOff, stageDrain, stageRemovePeer, stageReset, stageDeleteNode, stageVerifyRemoval},
	// The node leaves its cluster and keeps its peer and its components (handover.go).
	"Return": {stagePreflight, stagePark, stageDrain, stageDeleteNode, stageHold},
}

func operationStages(op *stationv1alpha1.NodeOperation) ([]string, bool) {
	// A return without the robot: what is done on it (Park) is owed (HandoverOwedAnnotation).
	if op.Spec.Action == "Return" && op.Annotations[robotOfflineOperation] != "" {
		return []string{stagePreflight, stageDrain, stageDeleteNode, stageHold}, true
	}
	if isRejoin(op) {
		return []string{stagePreflight, stageVerifyNode, stageVerifyRLark}, true
	}
	if op.Spec.Action == "Join" && op.Spec.Holder == RobotHeldVendor {
		return []string{stagePreflight, stageUplink, stagePush, stageInstall}, true
	}
	// The entry device keeps its keys: what the vendor's software trusts of it stays.
	if op.Spec.Action == "Join" && op.Spec.Holder == RobotHeldRLark && op.Annotations[robotKeptOperation] != "" {
		return []string{stageResume, stageVerifyNode, stageDeclare, stageVerifyRLark, stageSchedulable}, true
	}
	if op.Spec.Action == "Join" && op.Spec.Holder == RobotHeldRLark {
		return []string{stageIdle, stagePreflight, stageUplink, stagePush, stageInstall, stageVerifyNode, stageVerifyRLark, stageSettle, stageVerifyAddons, stageSchedulable}, true
	}
	stages, ok := nodeOperationStages[op.Spec.Action]
	return stages, ok
}

func (r *NodeOperationReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	op := &stationv1alpha1.NodeOperation{}
	if err := r.reader.Get(ctx, req.NamespacedName, op); apierrors.IsNotFound(err) {
		return reconcile.Result{}, nil
	} else if err != nil {
		return reconcile.Result{}, fmt.Errorf("read node operation: %w", err)
	}
	if op.DeletionTimestamp != nil {
		return reconcile.Result{}, nil
	}
	// Blocked is terminal: the stage stopped with a recorded reason. An
	// administrator retries by asking for a new operation (a new request ID),
	// which starts at Preflight and cannot race this one. Retrying here would
	// let a second operation run concurrently.
	if op.Status.Phase == "Succeeded" || op.Status.Phase == "Failed" || op.Status.Phase == "Blocked" {
		return reconcile.Result{}, nil
	}
	clusterID, err := r.registrations.ClusterOfNamespace(ctx, op.Namespace)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("resolve cluster: %w", err)
	}
	if clusterID != op.Spec.ClusterID {
		return reconcile.Result{}, ErrInvalidRegistration
	}
	stages, ok := operationStages(op)
	if !ok {
		return reconcile.Result{}, errors.New("unsupported node operation action")
	}
	next := 0 // the stage after the last one done
	if op.Status.Stage != "" {
		if next = slices.Index(stages, op.Status.Stage) + 1; next == 0 {
			return reconcile.Result{}, errors.New("unknown node operation stage")
		}
	}
	if next == len(stages) {
		return reconcile.Result{}, r.complete(ctx, op)
	}
	return r.runStage(ctx, op, stages[next])
}

// runStage takes the operation's next stage one pass further.
func (r *NodeOperationReconciler) runStage(ctx context.Context, op *stationv1alpha1.NodeOperation, stage string) (reconcile.Result, error) {
	// A removal named by the node's name alone is of the Node its Preflight
	// found, or, when it found none, of what RLark keeps of the name.
	target := op.DeepCopy()
	if target.Spec.Action != "Join" && target.Spec.NodeUID == "" {
		target.Spec.NodeUID = op.Status.NodeUID
	}
	done, uid, err := r.executor.Execute(ctx, target, stage)
	if err != nil {
		if ctx.Err() != nil {
			return reconcile.Result{}, ctx.Err()
		}
		if apierrors.IsConflict(err) { // another writer got there first: the stage reads again
			return reconcile.Result{RequeueAfter: handoverPoll}, nil
		}
		if r.verifiesAgain(op, stage, err) {
			log.FromContext(ctx).Error(err, "the member API does not answer; the stage looks again", "node", op.Spec.NodeName, "stage", stage)
			return lookAgain(op), nil
		}
		if patchErr := r.block(ctx, op, stage, err); patchErr != nil {
			return reconcile.Result{}, patchErr
		}
		return reconcile.Result{}, fmt.Errorf("node operation %s: %w", stage, err)
	}
	r.unanswered.Delete(op.UID)
	if !done {
		return lookAgain(op), nil
	}
	asked, found := op.Spec.NodeUID, op.Status.NodeUID
	if uid != "" && (asked != "" && asked != uid || found != "" && found != uid) {
		return reconcile.Result{}, ErrNodeIdentityChanged
	}
	log.FromContext(ctx).Info("stage done", "node", op.Spec.NodeName, "stage", stage,
		"seconds", time.Since(op.CreationTimestamp.Time).Round(100*time.Millisecond).Seconds())
	if err := r.recordStage(ctx, op, target, stage, uid); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{Requeue: true}, nil
}

// lookAgain is when a stage that is not done yet is looked at again.
func lookAgain(op *stationv1alpha1.NodeOperation) reconcile.Result {
	if op.Spec.Holder != "" { // a change of hands
		return reconcile.Result{RequeueAfter: handoverPoll}
	}
	return reconcile.Result{RequeueAfter: 5 * time.Second}
}

// verifiesAgain says whether a failed stage is a verification, which changes nothing, that the member API has not
// answered for less than verifyPatience.
func (r *NodeOperationReconciler) verifiesAgain(op *stationv1alpha1.NodeOperation, stage string, failure error) bool {
	if !slices.Contains(verifyStages, stage) || !apiUnanswered(failure) {
		r.unanswered.Delete(op.UID)
		return false
	}
	since, _ := r.unanswered.LoadOrStore(op.UID, time.Now())
	if time.Since(since.(time.Time)) < verifyPatience {
		return true
	}
	r.unanswered.Delete(op.UID)
	return false
}

// apiUnanswered says whether a request to a cluster's API got no answer, or only the API's own failure (5xx, throttled).
func apiUnanswered(err error) bool {
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		return status.Status().Code >= http.StatusInternalServerError || status.Status().Code == http.StatusTooManyRequests
	}
	return apiUnreachable(err)
}

func apiUnreachable(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr)
}

// complete ends an operation whose stages are all done.
func (r *NodeOperationReconciler) complete(ctx context.Context, op *stationv1alpha1.NodeOperation) error {
	updated := op.DeepCopy()
	updated.Status.Phase = "Succeeded"
	updated.Status.ObservedGeneration = op.Generation
	now := metav1.Now()
	updated.Status.CompletedAt = &now
	if err := r.client.Status().Patch(ctx, updated, client.MergeFromWithOptions(op, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("complete node operation: %w", err)
	}
	return nil
}

// block stops the operation at stage with why.
func (r *NodeOperationReconciler) block(ctx context.Context, op *stationv1alpha1.NodeOperation, stage string, failure error) error {
	updated := op.DeepCopy()
	updated.Status.Phase = "Blocked"
	updated.Status.ObservedGeneration = op.Generation
	reason, message := nodeOperationFailureCondition(stage, failure)
	apimeta.SetStatusCondition(&updated.Status.Conditions, metav1.Condition{Type: "Progressing", Status: metav1.ConditionFalse, Reason: reason, Message: message, ObservedGeneration: op.Generation})
	if err := r.client.Status().Patch(ctx, updated, client.MergeFromWithOptions(op, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("record node operation failure: %w", err)
	}
	return nil
}

// recordStage says on the operation that stage is done, and the node's UID it found.
func (r *NodeOperationReconciler) recordStage(ctx context.Context, op, target *stationv1alpha1.NodeOperation, stage, uid string) error {
	// A stage may write to the operation (Resume records what the robot said): its status goes on top of that.
	updated := target.DeepCopy()
	updated.Status.Phase = "Running"
	updated.Status.Stage = stage
	updated.Status.ObservedGeneration = op.Generation
	message := "Verified node operation stage " + stage
	if target.Spec.Action == "Remove" && target.Spec.NodeUID == "" && uid == "" {
		message += ": the node is not in its cluster; what RLark keeps of " + op.Spec.NodeName + " is cleared"
	}
	apimeta.SetStatusCondition(&updated.Status.Conditions, metav1.Condition{Type: "Progressing", Status: metav1.ConditionTrue, Reason: "StageCompleted", Message: message, ObservedGeneration: op.Generation})
	// The time of this stage, by which the console tells an operation that hangs: SetStatusCondition keeps the first's.
	apimeta.FindStatusCondition(updated.Status.Conditions, "Progressing").LastTransitionTime = metav1.Now()
	if uid != "" {
		updated.Status.NodeUID = uid
	}
	if err := r.client.Status().Patch(ctx, updated, client.MergeFromWithOptions(target, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("record node operation stage: %w", err)
	}
	return nil
}

// memberClusterUnreachable separates a member API that cannot be reached from
// a stage that failed for another reason. Without this distinction the
// operation message would send an administrator to controller logs while the
// real cause is an offline cluster or an API endpoint on the node itself.
// The removal and verify stages wait on the member API; a Join's others use SSH.
func memberClusterUnreachable(stage string, err error) bool {
	asksMember := slices.Contains(nodeOperationStages["Remove"], stage) || slices.Contains(verifyStages, stage)
	return asksMember && apiUnreachable(err)
}

func nodeOperationFailureCondition(stage string, err error) (string, string) {
	if problem := machineProblem(err); problem != "" {
		return problem, "Node operation stage " + stage + " could not log in to the machine: " + err.Error()
	}
	if memberClusterUnreachable(stage, err) {
		return "MemberClusterUnreachable", "Node operation stage " + stage + " could not reach the member cluster API before the timeout. The cluster, its API endpoint, or its credentials may be offline; retry once the cluster is reachable."
	}
	switch {
	case errors.Is(err, ErrRejoinStateUnavailable):
		return "RejoinStateUnavailable", err.Error()
	case errors.Is(err, ErrVendorBusy):
		return "VendorBusy", err.Error()
	case errors.Is(err, ErrInstallerFailed):
		return "InstallerFailed", err.Error()
	case errors.Is(err, ErrNodeIdentityChanged):
		return "NodeIdentityChanged", "Node UID changed or the target Node is deleting; no different Node was modified. If the node's record shows a conflict, delete the record and the node registers again."
	case errors.Is(err, ErrNodeDrainBlocked):
		return "DrainBlocked", err.Error()
	case errors.Is(err, ErrNodeStageUnavailable):
		return "PrerequisiteUnavailable", "A required node-operation integration or permission is not configured."
	case errors.Is(err, ErrNodeDeclaredInSiteNetwork):
		return "DeclaredInSiteNetwork", err.Error()
	case errors.Is(err, ErrNodeAlreadyConfigured):
		return "NodeAlreadyConfigured", "The target already has Kubernetes configuration; automatic adoption is not allowed."
	default:
		return "StageFailed", "Node operation stage " + stage + " failed; inspect controller logs and current Node state before retrying."
	}
}

func (r *NodeOperationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).For(&stationv1alpha1.NodeOperation{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: r.Concurrency}).Complete(r)
}
