package controller

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// entryLoginKey is the key RLark logs in to a machine's entry device by: the
// one it was seen with, unless no class recognises it. Such a machine is
// logged in to only by the key it was admitted with or was given when it
// joined, whatever a scan has seen at its hardware address since.
func entryLoginKey(machine *stationv1alpha1.Machine, ownKey string) string {
	seen, admit := machine.Status.Entry.HostKeyFingerprint, machine.Spec.Admit
	if admit == nil || admit.HostKeyFingerprint == "" || seen == admit.HostKeyFingerprint || seen == ownKey {
		return seen
	}
	return cmp.Or(ownKey, admit.HostKeyFingerprint)
}

// joinRequest is what asks for a NodeOperation: an admission's generation or a rejoin request.
type joinRequest struct {
	id, operation, by string
	// nodeUID is the Node instance a rejoin is of.
	nodeUID string
	// holder is who the robot is to be held by; empty leaves it with the one it has.
	holder string
}

// startJoin starts the join of the admission the Machine has at this generation.
func (r *MachineReconciler) startJoin(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace, requestedBy string,
) error {
	generation := strconv.FormatInt(machine.Generation, 10)
	request := joinRequest{
		id:        machine.Name + "-" + generation,
		operation: "join-" + machine.Status.NodeName + "-" + generation,
		by:        requestedBy,
	}
	if machine.Spec.Admit != nil {
		request.holder = machine.Spec.Admit.Holder
	}
	return r.startJoinRequest(ctx, machine, class, namespace, request)
}

// startJoinRequest creates the NodeOperation of a request.
func (r *MachineReconciler) startJoinRequest(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace string, request joinRequest,
) error {
	status := &machine.Status
	admission, err := readAdmission(ctx, r.Reader, namespace, status.NodeName)
	if err != nil {
		return err
	}
	action, annotations := joinAction(machine, admission, request.holder)
	annotations[stationv1alpha1.MachineRequestAnnotation] = strconv.FormatInt(machine.Generation, 10)
	if action == stationv1alpha1.NodeOperationJoin && request.holder == stationv1alpha1.RobotHeldVendor {
		if err := setRobotHolder(ctx, r.Reader, r.Client, client.ObjectKeyFromObject(admission), request.holder); err != nil {
			return err
		}
	}
	operation := &stationv1alpha1.NodeOperation{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: request.operation,
			Labels: map[string]string{stationv1alpha1.MachineLabel: machine.Name}, Annotations: annotations,
		},
		Spec: stationv1alpha1.NodeOperationSpec{
			RequestID:   request.id,
			Action:      action,
			ClusterID:   status.ClusterID,
			NodeName:    status.NodeName,
			NodeUID:     request.nodeUID,
			Admission:   status.NodeName,
			NodeClass:   class.Name,
			RequestedBy: request.by,
			Holder:      request.holder,
			SSH:         machineConnection(status, class.Spec.Access),
		},
	}
	spent, err := r.createOperation(ctx, machine, operation, AdmissionNodeRemoved(admission))
	if err != nil {
		return err
	}
	if spent {
		noNode(status)
		status.Problem, status.Message = "", "its node was removed; admit it again to join"
		return nil
	}
	status.Phase, status.Operation = stationv1alpha1.MachineAdmitted, operation.Name
	status.Problem, status.Message = "", ""
	return nil
}

// joinAction is what brings a machine to the one who is to hold it, and what its operation is told beside it. A robot
// RLark holds, or whose handover is owed, is returned to its vendor; any other machine is joined.
func joinAction(
	machine *stationv1alpha1.Machine, admission *stationv1alpha1.NodeAdmission, holder string,
) (action string, annotations map[string]string) {
	annotations = map[string]string{}
	switch holder {
	case stationv1alpha1.RobotHeldRLark: // it is RLark's once the vendor's software lets go (Idle, Resume)
		if kept := admission.Annotations[RobotKeptAnnotation]; kept != "" {
			annotations[robotKeptOperation] = kept
		}
	case stationv1alpha1.RobotHeldVendor:
		owed := admission.Annotations[HandoverOwedAnnotation] != ""
		if owed || admission.Spec.Labels[stationv1alpha1.RobotHolderLabel] == stationv1alpha1.RobotHeldRLark {
			// It is the vendor's once RLark has let go (Hold); without the robot, what is done on it is owed, and
			// done by a return of its own once it answers.
			if machine.Spec.Admit.Offline && !owed {
				annotations[robotOfflineOperation] = "true"
			}
			return stationv1alpha1.NodeOperationReturn, annotations
		}
	}
	return stationv1alpha1.NodeOperationJoin, annotations
}

// machineConnection is how an operation logs in to the machine: to its computer, through its entry device.
func machineConnection(status *stationv1alpha1.MachineStatus, access *stationv1alpha1.NodeClassAccess) *stationv1alpha1.NodeSSHConnection {
	return &stationv1alpha1.NodeSSHConnection{
		Address: access.Node.Address, Port: access.Node.Port, User: access.Node.User, HostKeyFingerprint: status.NodeHostKeyFingerprint,
		Jump: &stationv1alpha1.NodeSSHHop{
			Address: status.Entry.Address, Port: access.Entry.Port, User: access.Entry.User,
			HostKeyFingerprint: status.Entry.HostKeyFingerprint, Via: status.Entry.Via,
		},
	}
}

// createOperation creates the operation of a request, unless a pass before made it. The request is spent when it
// joined the machine already, as a node removed since: the machine waits to be admitted again.
func (r *MachineReconciler) createOperation(
	ctx context.Context, machine *stationv1alpha1.Machine, operation *stationv1alpha1.NodeOperation, nodeRemoved bool,
) (spent bool, err error) {
	// Another request's record may have the name, or an earlier Machine's of the same name: the Machine was
	// made anew since (its generations begin again) and its earlier operations stayed. Following it would
	// take that request's end for this one's, so this request then gets a name of its own, the same at every
	// pass: a pass whose status was not written finds the operation it made.
	for _, name := range []string{operation.Name, operation.Name + "-" + string(machine.UID)} {
		operation.Name = name
		existing, created, err := r.createOrRead(ctx, machine, operation)
		if err != nil {
			return false, err
		}
		spent := nodeRemoved && existing.Status.Phase == stationv1alpha1.NodeOperationSucceeded
		sinceMachine := !existing.CreationTimestamp.Before(&machine.CreationTimestamp)
		ownRequest := existing.Spec.RequestID == operation.Spec.RequestID && sinceMachine
		if created || spent || ownRequest {
			return spent, nil
		}
	}
	return false, nil
}

// createOrRead answers the operation that has the name now: the one given, created, or the one that was there already.
func (r *MachineReconciler) createOrRead(
	ctx context.Context, machine *stationv1alpha1.Machine, operation *stationv1alpha1.NodeOperation,
) (existing *stationv1alpha1.NodeOperation, created bool, err error) {
	err = r.Client.Create(ctx, operation)
	if err == nil {
		return operation, true, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, false, fmt.Errorf("start the join of Machine %s: %w", machine.Name, err)
	}
	existing = &stationv1alpha1.NodeOperation{}
	if err := r.Reader.Get(ctx, client.ObjectKeyFromObject(operation), existing); err != nil {
		return nil, false, fmt.Errorf("read the join of Machine %s: %w", machine.Name, err)
	}
	return existing, false, nil
}

// robotHands is how a joined machine stands with who is to hold it.
type robotHands int

const (
	// handsNotTracked: it does not pass between its vendor and RLark, or its node was removed.
	handsNotTracked robotHands = iota
	// handsAsAsked: the one it was admitted for holds it.
	handsAsAsked
	// handsToChange: it is to go to the other one, or its handover to its vendor is owed and can be done now.
	handsToChange
)

// handsOf says whether a joined machine is a robot that passes between its
// vendor and RLark, and whether it has to change hands. Such a
// robot is not looked at anew: its entry device keeps its factory's key, and
// held by its vendor it has no kubelet that says what node it is.
func (r *MachineReconciler) handsOf(ctx context.Context, machine *stationv1alpha1.Machine, node machineNode) (robotHands, error) {
	admit := machine.Spec.Admit
	if admit == nil || admit.Holder == "" || machine.Status.Operation == "" {
		return handsNotTracked, nil
	}
	holder, err := r.holderOf(ctx, machine, node)
	if holder == "" || err != nil || node.removed() {
		return handsNotTracked, err
	}
	if holder != admit.Holder {
		return handsToChange, nil
	}
	// Returned without the robot, which answers again (HeldRobotReconciler took the Machine's offline back):
	// its owed handover is a return of its own.
	owed := node.admission != nil && node.admission.Annotations[HandoverOwedAnnotation] != ""
	if owed && holder == stationv1alpha1.RobotHeldVendor && !admit.Offline {
		return handsToChange, nil
	}
	return handsAsAsked, nil
}

// holderOf is who holds a joined machine: whom its last operation gave it to, or else who its NodeAdmission says;
// empty for one that does not change hands.
func (r *MachineReconciler) holderOf(ctx context.Context, machine *stationv1alpha1.Machine, node machineNode) (string, error) {
	operation, err := readOperation(ctx, r.Reader, node.namespace, machine.Status.Operation)
	// An operation that is gone (its record cleaned up) says nothing of who holds the robot: its NodeAdmission does.
	if err != nil && !apierrors.IsNotFound(err) {
		return "", err
	}
	if err == nil && operation.Spec.Holder != "" {
		return operation.Spec.Holder, nil
	}
	if node.admission == nil {
		return "", fmt.Errorf("NodeAdmission %s of joined Machine %s is missing", machine.Status.NodeName, machine.Name)
	}
	return node.admission.Spec.Labels[stationv1alpha1.RobotHolderLabel], nil
}

// follow says on the Machine how its join goes.
func (r *MachineReconciler) follow(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, node machineNode,
) (reconcile.Result, error) {
	status := &machine.Status
	operation, err := readOperation(ctx, r.Reader, node.namespace, status.Operation)
	if apierrors.IsNotFound(err) {
		// Its join was taken away; the machine is looked at anew.
		status.Phase, status.Operation, status.InspectedAt = stationv1alpha1.MachineDiscovered, "", nil
		return reconcile.Result{Requeue: true}, nil
	} else if err != nil {
		return reconcile.Result{}, err
	}
	switch operation.Status.Phase {
	case stationv1alpha1.NodeOperationSucceeded:
		// Read after the operation: its last stage may have just recorded the entry device's new key.
		admission, err := readAdmission(ctx, r.Reader, node.namespace, status.NodeName)
		if err != nil {
			return reconcile.Result{}, err
		}
		if key := admission.Annotations[stationv1alpha1.EntryHostKeyAnnotation]; key != "" {
			status.Entry.HostKeyFingerprint = key
		}
		status.Phase, status.Problem, status.Message = stationv1alpha1.MachineJoined, "", ""
	case stationv1alpha1.NodeOperationBlocked:
		// Asked for again since: the stopped join gives way to a new one. A rejoin's operation is of the
		// generation it was asked at too, so a change of hands asked after it stopped replaces it.
		generation := strconv.FormatInt(machine.Generation, 10)
		if machine.Spec.Admit != nil && operation.Annotations[stationv1alpha1.MachineRequestAnnotation] != generation {
			if err := r.Client.Delete(ctx, operation); err != nil && !apierrors.IsNotFound(err) {
				return reconcile.Result{}, fmt.Errorf("remove the stopped NodeOperation %s: %w", operation.Name, err)
			}
			status.Entry.HostKeyFingerprint = entryLoginKey(machine, node.ownKey)
			return reconcile.Result{}, r.startJoin(ctx, machine, class, node.namespace, machine.Spec.Admit.RequestedBy)
		}
		status.Problem, status.Message = stoppedJoin(operation)
	default:
		status.Problem, status.Message = "", ""
	}
	return reconcile.Result{}, nil
}

// loginProblems are the reasons a join stops for that are problems of the machine itself.
var loginProblems = []string{
	stationv1alpha1.MachineCredentialRejected, stationv1alpha1.MachineHostKeyChanged,
	stationv1alpha1.MachineNodeCredentialRejected, stationv1alpha1.MachineNodeHostKeyChanged,
	stationv1alpha1.MachineEntryUnreachable, stationv1alpha1.MachineNodeUnreachable, stationv1alpha1.MachineHubUnreachable,
}

// stoppedJoin is what a Machine says of its join that stopped: what the operation was Blocked with.
func stoppedJoin(operation *stationv1alpha1.NodeOperation) (problem, message string) {
	progressing := apimeta.FindStatusCondition(operation.Status.Conditions, "Progressing")
	if slices.Contains(loginProblems, progressing.Reason) {
		return progressing.Reason, progressing.Message
	}
	return stationv1alpha1.MachineJoinBlocked, progressing.Message
}
