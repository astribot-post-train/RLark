package controller

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// rejoin brings a joined robot back under the node and the tunnel identity it
// has, through its existing NodeAdmission and the class's accounts.
func (r *MachineReconciler) rejoin(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, node machineNode) error {
	status, requestID := &machine.Status, machine.Spec.RejoinRequestID
	retried, err := r.rejoinStopped(ctx, status, node.namespace)
	if err != nil {
		return err
	}
	refuse := func(why string) error {
		status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, why
		return nil
	}
	switch {
	case status.Phase != stationv1alpha1.MachineJoined && !retried || status.NodeName == "" || status.ClusterID == "":
		return refuse("machine is not an existing joined node")
	case node.admission == nil:
		return refuse("the existing NodeAdmission is missing")
	case !admissionOfRobot(node.admission.Spec, status, class.Name):
		return refuse("the existing NodeAdmission identity does not match this Robot Machine")
	}
	// The rejoin is of the Node instance the robot's record names: the install
	// check refuses a member Node of another UID.
	enrollment := &stationv1alpha1.NetworkEnrollment{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: node.namespace, Name: status.NodeName}, enrollment); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("read NetworkEnrollment %s: %w", status.NodeName, err)
	}
	if enrollment.Spec.NodeUID == "" {
		return refuse("the existing node's record names no Node UID")
	}
	digest := sha256.Sum256([]byte(status.NodeName + "\x00" + requestID))
	status.Entry.HostKeyFingerprint = entryLoginKey(machine, node.ownKey)
	// It names no holder: the robot keeps the one it has.
	if err := r.startJoinRequest(ctx, machine, class, node.namespace, joinRequest{
		id: rejoinRequestPrefix + requestID, operation: "join-" + rejoinRequestPrefix + hex.EncodeToString(digest[:8]),
		by: cmp.Or(machine.Spec.RejoinRequestedBy, "station-controller"), nodeUID: enrollment.Spec.NodeUID,
	}); err != nil {
		return err
	}
	status.RejoinRequestID = requestID
	return nil
}

// rejoinStopped says whether the machine's last rejoin ended without the node: it can be asked for again.
func (r *MachineReconciler) rejoinStopped(ctx context.Context, status *stationv1alpha1.MachineStatus, namespace string) (bool, error) {
	if status.Phase != stationv1alpha1.MachineAdmitted || status.RejoinRequestID == "" || status.Operation == "" {
		return false, nil
	}
	previous := &stationv1alpha1.NodeOperation{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.Operation}, previous); err != nil {
		return false, fmt.Errorf("read previous rejoin operation %s: %w", status.Operation, err)
	}
	return previous.Status.Phase == "Failed" || previous.Status.Phase == "Blocked", nil
}

// admissionOfRobot says whether an admission is of the robot itself: its cluster, its serial, its class.
func admissionOfRobot(spec stationv1alpha1.NodeAdmissionSpec, status *stationv1alpha1.MachineStatus, class string) bool {
	return spec.ClusterID == status.ClusterID && spec.Serial != "" && spec.Serial == status.Serial && spec.NodeClass == class &&
		spec.Machine != nil && spec.Machine.Category == stationv1alpha1.MachineCategoryRobot
}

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

func (r *MachineReconciler) startJoin(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace, requestedBy string) error {
	generation := strconv.FormatInt(machine.Generation, 10)
	request := joinRequest{id: machine.Name + "-" + generation, operation: "join-" + machine.Status.NodeName + "-" + generation, by: requestedBy}
	if machine.Spec.Admit != nil {
		request.holder = machine.Spec.Admit.Holder
	}
	return r.startJoinRequest(ctx, machine, class, namespace, request)
}

// startJoinRequest creates the NodeOperation of a request. A robot RLark holds
// is returned to its vendor; another is joined for the one who is to hold it.
func (r *MachineReconciler) startJoinRequest(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace string, request joinRequest) error {
	status, access := &machine.Status, class.Spec.Access
	name, admission := types.NamespacedName{Namespace: namespace, Name: status.NodeName}, &stationv1alpha1.NodeAdmission{}
	if err := r.Reader.Get(ctx, name, admission); err != nil {
		return fmt.Errorf("read NodeAdmission %s: %w", name.Name, err)
	}
	action, annotations := "Join", map[string]string{machineRequestAnnotation: strconv.FormatInt(machine.Generation, 10)}
	owed := admission.Annotations[HandoverOwedAnnotation] != ""
	switch {
	case request.holder == "":
	case request.holder == RobotHeldRLark: // it is RLark's once the vendor's software lets go (Idle, Resume)
		if kept := admission.Annotations[RobotKeptAnnotation]; kept != "" {
			annotations[robotKeptOperation] = kept
		}
	case admission.Spec.Labels[RobotHolderLabel] == RobotHeldRLark || owed:
		// It is the vendor's once RLark has let go (Hold); without the robot, what is done on it is owed, and
		// done by a return of its own once it answers.
		action = "Return"
		if machine.Spec.Admit.Offline && !owed {
			annotations[robotOfflineOperation] = "true"
		}
	default:
		if err := setRobotHolder(ctx, r.Reader, r.Client, name, request.holder, false); err != nil {
			return err
		}
	}
	operation := &stationv1alpha1.NodeOperation{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: request.operation, Labels: map[string]string{stationv1alpha1.MachineLabel: machine.Name}, Annotations: annotations},
		Spec: stationv1alpha1.NodeOperationSpec{RequestID: request.id, Action: action, ClusterID: status.ClusterID, NodeName: status.NodeName, NodeUID: request.nodeUID,
			Admission: status.NodeName, NodeClass: class.Name, RequestedBy: request.by, Holder: request.holder,
			SSH: &stationv1alpha1.NodeSSHConnection{Address: access.Node.Address, Port: access.Node.Port, User: access.Node.User, HostKeyFingerprint: status.NodeHostKeyFingerprint,
				Jump: &stationv1alpha1.NodeSSHHop{Address: status.Entry.Address, Port: access.Entry.Port, User: access.Entry.User, HostKeyFingerprint: status.Entry.HostKeyFingerprint, Via: status.Entry.Via}}},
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
	status.Phase, status.Operation, status.Problem, status.Message = stationv1alpha1.MachineAdmitted, operation.Name, "", ""
	return nil
}

// createOperation creates the operation of a request, unless a pass before made it. The request is spent when it
// joined the machine already, as a node removed since: the machine waits to be admitted again.
func (r *MachineReconciler) createOperation(ctx context.Context, machine *stationv1alpha1.Machine, operation *stationv1alpha1.NodeOperation, nodeRemoved bool) (spent bool, err error) {
	for renamed := false; ; renamed = true {
		err := r.Client.Create(ctx, operation)
		if err == nil {
			return false, nil
		}
		if !apierrors.IsAlreadyExists(err) {
			return false, fmt.Errorf("start the join of Machine %s: %w", machine.Name, err)
		}
		existing := &stationv1alpha1.NodeOperation{}
		if err := r.Reader.Get(ctx, client.ObjectKeyFromObject(operation), existing); err != nil {
			return false, fmt.Errorf("read the join of Machine %s: %w", machine.Name, err)
		}
		if existing.Status.Phase == "Succeeded" && nodeRemoved {
			return true, nil
		}
		ownRequest := existing.Spec.RequestID == operation.Spec.RequestID && !existing.CreationTimestamp.Before(&machine.CreationTimestamp)
		if renamed || ownRequest {
			return false, nil
		}
		// Another request's record under this name, or an earlier Machine's of the same name: the Machine was
		// made anew since (its generations begin again) and its earlier operations stayed. Following it would
		// take that request's end for this one's, so this request gets a name of its own, the same at every pass:
		// a pass whose status was not written finds the operation it made.
		operation.Name += "-" + string(machine.UID)
	}
}

// held answers for a joined robot that passes between its vendor and RLark.
// It keeps the key its entry device left the factory with, and held by its
// vendor it has no kubelet that says what node it is: it is not looked at
// anew. Asked since to change hands, it begins to.
func (r *MachineReconciler) held(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, node machineNode) (bool, error) {
	status, admit := &machine.Status, machine.Spec.Admit
	// An operation that is gone (its record cleaned up) says nothing of who holds the robot: its NodeAdmission does.
	operation := &stationv1alpha1.NodeOperation{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: node.namespace, Name: status.Operation}, operation); err != nil && !apierrors.IsNotFound(err) {
		return true, fmt.Errorf("read NodeOperation %s: %w", status.Operation, err)
	}
	holder, owed := operation.Spec.Holder, false
	if admission := node.admission; admission != nil {
		if AdmissionNodeRemoved(admission) {
			return false, nil
		}
		holder = cmp.Or(holder, admission.Spec.Labels[RobotHolderLabel])
		owed = admission.Annotations[HandoverOwedAnnotation] != ""
	} else if holder == "" {
		return true, fmt.Errorf("NodeAdmission %s of joined Machine %s is missing", status.NodeName, machine.Name)
	}
	if holder == "" {
		return false, nil
	}
	// Returned without the robot, which answers again (HeldRobotReconciler took the Machine's offline back):
	// its owed handover is a return of its own.
	owedNow := holder == RobotHeldVendor && owed && !admit.Offline
	if holder == admit.Holder && !owedNow {
		return true, nil
	}
	return true, r.startJoin(ctx, machine, class, node.namespace, admit.RequestedBy)
}

// follow says on the Machine how its join goes.
func (r *MachineReconciler) follow(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, node machineNode) (reconcile.Result, error) {
	status := &machine.Status
	operation := &stationv1alpha1.NodeOperation{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: node.namespace, Name: status.Operation}, operation); apierrors.IsNotFound(err) {
		// Its join was taken away; the machine is looked at anew.
		status.Phase, status.Operation, status.InspectedAt = stationv1alpha1.MachineDiscovered, "", nil
		return reconcile.Result{Requeue: true}, nil
	} else if err != nil {
		return reconcile.Result{}, fmt.Errorf("read NodeOperation %s: %w", status.Operation, err)
	}
	switch operation.Status.Phase {
	case "Succeeded":
		// Read after the operation: its last stage may have just recorded the entry device's new key.
		admission := &stationv1alpha1.NodeAdmission{}
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: node.namespace, Name: status.NodeName}, admission); err != nil {
			return reconcile.Result{}, fmt.Errorf("read NodeAdmission %s: %w", status.NodeName, err)
		}
		if key := admission.Annotations[EntryHostKeyAnnotation]; key != "" {
			status.Entry.HostKeyFingerprint = key
		}
		status.Phase, status.Problem, status.Message = stationv1alpha1.MachineJoined, "", ""
	case "Blocked", "Failed":
		// Asked for again since: the stopped join gives way to a new one. A rejoin's operation is of the
		// generation it was asked at too, so a change of hands asked after it stopped replaces it.
		if machine.Spec.Admit != nil && operation.Annotations[machineRequestAnnotation] != strconv.FormatInt(machine.Generation, 10) {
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
var loginProblems = []string{stationv1alpha1.MachineCredentialRejected, stationv1alpha1.MachineHostKeyChanged, stationv1alpha1.MachineNodeCredentialRejected, stationv1alpha1.MachineNodeHostKeyChanged,
	stationv1alpha1.MachineEntryUnreachable, stationv1alpha1.MachineNodeUnreachable, stationv1alpha1.MachineHubUnreachable}

// stoppedJoin is what a Machine says of its join that stopped.
func stoppedJoin(operation *stationv1alpha1.NodeOperation) (problem, message string) {
	progressing := apimeta.FindStatusCondition(operation.Status.Conditions, "Progressing")
	if progressing == nil {
		return stationv1alpha1.MachineJoinBlocked, "the join stopped"
	}
	if slices.Contains(loginProblems, progressing.Reason) {
		return progressing.Reason, progressing.Message
	}
	return stationv1alpha1.MachineJoinBlocked, progressing.Message
}
