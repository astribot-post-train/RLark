package controller

import (
	"context"
	"errors"
	"fmt"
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
	Client   client.Client
	Reader   client.Reader
	Clusters ClusterResolver
	Executor NodeOperationExecutor

	// unanswered is, by operation UID, since when the member API has not answered its verification.
	unanswered sync.Map
}

// nodeOperationsAtOnce lets every robot of a site change hands at once (a whole site is asked together): each
// operation is its own machine.
const nodeOperationsAtOnce = 128

// verifyPatience is how long a verification looks again while the member API does not answer: a takeover whose robot is
// installed already is not given up for one request that was lost.
const verifyPatience = 5 * time.Minute

// handoverPoll is how often a change of hands looks again: people wait for it.
const handoverPoll = 500 * time.Millisecond

func (r *NodeOperationReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	op := &stationv1alpha1.NodeOperation{}
	if err := r.Reader.Get(ctx, req.NamespacedName, op); apierrors.IsNotFound(err) {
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
	if slices.Contains([]string{stationv1alpha1.NodeOperationSucceeded, stationv1alpha1.NodeOperationFailed, stationv1alpha1.NodeOperationBlocked}, op.Status.Phase) {
		return reconcile.Result{}, nil
	}
	clusterID, err := r.Clusters.ClusterOfNamespace(ctx, op.Namespace)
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
	if target.Spec.Action != stationv1alpha1.NodeOperationJoin && target.Spec.NodeUID == "" {
		target.Spec.NodeUID = op.Status.NodeUID
	}
	done, uid, err := r.Executor.Execute(ctx, target, stage)
	if err != nil {
		return r.stageFailed(ctx, op, stage, err)
	}
	r.unanswered.Delete(op.UID)
	if !done {
		return lookAgain(op), nil
	}
	for _, known := range []string{op.Spec.NodeUID, op.Status.NodeUID} {
		if uid != "" && known != "" && known != uid {
			return reconcile.Result{}, ErrNodeIdentityChanged
		}
	}
	log.FromContext(ctx).Info("stage done", "node", op.Spec.NodeName, "stage", stage,
		"seconds", time.Since(op.CreationTimestamp.Time).Round(100*time.Millisecond).Seconds())
	if err := r.recordStage(ctx, op, target, stage, uid); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{Requeue: true}, nil
}

// stageFailed stops the operation, unless the stage only has to look again.
func (r *NodeOperationReconciler) stageFailed(ctx context.Context, op *stationv1alpha1.NodeOperation, stage string, failure error) (reconcile.Result, error) {
	if ctx.Err() != nil {
		return reconcile.Result{}, ctx.Err()
	}
	if apierrors.IsConflict(failure) { // another writer got there first: the stage reads again
		return reconcile.Result{RequeueAfter: handoverPoll}, nil
	}
	if r.verifiesAgain(op, stage, failure) {
		log.FromContext(ctx).Error(failure, "the member API does not answer; the stage looks again", "node", op.Spec.NodeName, "stage", stage)
		return lookAgain(op), nil
	}
	if err := r.block(ctx, op, stage, failure); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{}, fmt.Errorf("node operation %s: %w", stage, failure)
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
	since, _ := r.unanswered.LoadOrStore(op.UID, time.Now())
	again := slices.Contains(verifyStages, stage) && apiUnanswered(failure) && time.Since(since.(time.Time)) < verifyPatience
	if !again {
		r.unanswered.Delete(op.UID)
	}
	return again
}

// complete ends an operation whose stages are all done.
func (r *NodeOperationReconciler) complete(ctx context.Context, op *stationv1alpha1.NodeOperation) error {
	updated := op.DeepCopy()
	updated.Status.Phase = stationv1alpha1.NodeOperationSucceeded
	updated.Status.ObservedGeneration = op.Generation
	now := metav1.Now()
	updated.Status.CompletedAt = &now
	if err := r.Client.Status().Patch(ctx, updated, client.MergeFromWithOptions(op, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("complete node operation: %w", err)
	}
	return nil
}

// block stops the operation at stage with why.
func (r *NodeOperationReconciler) block(ctx context.Context, op *stationv1alpha1.NodeOperation, stage string, failure error) error {
	updated := op.DeepCopy()
	updated.Status.Phase = stationv1alpha1.NodeOperationBlocked
	updated.Status.ObservedGeneration = op.Generation
	reason, message := nodeOperationFailureCondition(stage, failure)
	apimeta.SetStatusCondition(&updated.Status.Conditions, metav1.Condition{
		Type: "Progressing", Status: metav1.ConditionFalse, Reason: reason, Message: message, ObservedGeneration: op.Generation,
	})
	if err := r.Client.Status().Patch(ctx, updated, client.MergeFromWithOptions(op, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("record node operation failure: %w", err)
	}
	return nil
}

// recordStage says on the operation that stage is done, and the node's UID it found.
func (r *NodeOperationReconciler) recordStage(ctx context.Context, op, target *stationv1alpha1.NodeOperation, stage, uid string) error {
	// A stage may write to the operation (Resume records what the robot said): its status goes on top of that.
	updated := target.DeepCopy()
	updated.Status.Phase = stationv1alpha1.NodeOperationRunning
	updated.Status.Stage = stage
	updated.Status.ObservedGeneration = op.Generation
	message := "Verified node operation stage " + stage
	if target.Spec.Action == stationv1alpha1.NodeOperationRemove && target.Spec.NodeUID == "" && uid == "" {
		message += ": the node is not in its cluster; what RLark keeps of " + op.Spec.NodeName + " is cleared"
	}
	apimeta.SetStatusCondition(&updated.Status.Conditions, metav1.Condition{
		Type: "Progressing", Status: metav1.ConditionTrue, Reason: "StageCompleted", Message: message, ObservedGeneration: op.Generation,
	})
	// The time of this stage, by which the console tells an operation that hangs: SetStatusCondition keeps the first's.
	apimeta.FindStatusCondition(updated.Status.Conditions, "Progressing").LastTransitionTime = metav1.Now()
	if uid != "" {
		updated.Status.NodeUID = uid
	}
	if err := r.Client.Status().Patch(ctx, updated, client.MergeFromWithOptions(target, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("record node operation stage: %w", err)
	}
	return nil
}

func (r *NodeOperationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).For(&stationv1alpha1.NodeOperation{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: nodeOperationsAtOnce}).Complete(r)
}
