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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// rejoin brings a joined robot back under the node and the tunnel identity it
// has, through its existing NodeAdmission and the class's accounts.
func (r *MachineReconciler) rejoin(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace string, admission *stationv1alpha1.NodeAdmission, ownKey string) error {
	status, requestID := &machine.Status, machine.Spec.RejoinRequestID
	retryStoppedRejoin := false
	if status.Phase == stationv1alpha1.MachineAdmitted && status.RejoinRequestID != "" && status.Operation != "" {
		previous := &stationv1alpha1.NodeOperation{}
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.Operation}, previous); err != nil {
			return fmt.Errorf("read previous rejoin operation %s: %w", status.Operation, err)
		}
		retryStoppedRejoin = previous.Status.Phase == "Failed" || previous.Status.Phase == "Blocked"
	}
	if (status.Phase != stationv1alpha1.MachineJoined && !retryStoppedRejoin) || status.NodeName == "" || status.ClusterID == "" {
		status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, "machine is not an existing joined node"
		return nil
	}
	if admission == nil {
		status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, "the existing NodeAdmission is missing"
		return nil
	}
	if spec := admission.Spec; spec.ClusterID != status.ClusterID || spec.Serial == "" || spec.Serial != status.Serial || spec.NodeClass != class.Name ||
		spec.Machine == nil || spec.Machine.Category != stationv1alpha1.MachineCategoryRobot {
		status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, "the existing NodeAdmission identity does not match this Robot Machine"
		return nil
	}
	// The rejoin is of the Node instance the robot's record names: the install
	// check refuses a member Node of another UID.
	enrollment := &stationv1alpha1.NetworkEnrollment{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, enrollment); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("read NetworkEnrollment %s: %w", status.NodeName, err)
	}
	if enrollment.Spec.NodeUID == "" {
		status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, "the existing node's record names no Node UID"
		return nil
	}
	digest := sha256.Sum256([]byte(status.NodeName + "\x00" + requestID))
	operationName := "join-" + rejoinRequestPrefix + hex.EncodeToString(digest[:8])
	status.Entry.HostKeyFingerprint = entryLoginKey(machine, ownKey)
	requestedBy := cmp.Or(machine.Spec.RejoinRequestedBy, "station-controller")
	if err := r.startJoinRequest(ctx, machine, class, namespace, requestedBy, rejoinRequestPrefix+requestID, operationName, enrollment.Spec.NodeUID, ""); err != nil {
		return err
	}
	status.RejoinRequestID = requestID
	return nil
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

func (r *MachineReconciler) startJoin(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace, requestedBy string) error {
	generation, holder := strconv.FormatInt(machine.Generation, 10), ""
	if machine.Spec.Admit != nil {
		holder = machine.Spec.Admit.Holder
	}
	return r.startJoinRequest(ctx, machine, class, namespace, requestedBy, machine.Name+"-"+generation, "join-"+machine.Status.NodeName+"-"+generation, "", holder)
}

// startJoinRequest creates the NodeOperation of a request; a rejoin's has no
// holder: it keeps the one the robot has.
func (r *MachineReconciler) startJoinRequest(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace, requestedBy, requestID, operationName, nodeUID, holder string) error {
	status, access := &machine.Status, class.Spec.Access
	// A robot RLark holds is returned to its vendor; another is joined for the one who is to hold it.
	action, kept, offline, name := "Join", "", false, types.NamespacedName{Namespace: namespace, Name: status.NodeName}
	admission := &stationv1alpha1.NodeAdmission{}
	if err := r.Reader.Get(ctx, name, admission); err != nil {
		return fmt.Errorf("read NodeAdmission %s: %w", name.Name, err)
	}
	if holder != "" {
		owed := admission.Annotations[HandoverOwedAnnotation] != ""
		switch {
		case holder == RobotHeldRLark: // it is RLark's once the vendor's software lets go (Idle, Resume)
			kept = admission.Annotations[RobotKeptAnnotation]
		case admission.Spec.Labels[RobotHolderLabel] == RobotHeldRLark || owed:
			// It is the vendor's once RLark has let go (Hold); without the robot, what is done on it is owed, and
			// done by a return of its own once it answers.
			action, offline = "Return", machine.Spec.Admit.Offline && !owed
		default:
			if err := setRobotHolder(ctx, r.Reader, r.Client, name, holder, false); err != nil {
				return err
			}
		}
	}
	operation := &stationv1alpha1.NodeOperation{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: operationName,
			Labels: map[string]string{MachineLabel: machine.Name}, Annotations: map[string]string{machineRequestAnnotation: strconv.FormatInt(machine.Generation, 10)}},
		Spec: stationv1alpha1.NodeOperationSpec{RequestID: requestID, Action: action, ClusterID: status.ClusterID, NodeName: status.NodeName, NodeUID: nodeUID,
			Admission: status.NodeName, NodeClass: class.Name, RequestedBy: requestedBy, Holder: holder,
			SSH: &stationv1alpha1.NodeSSHConnection{Address: access.Node.Address, Port: access.Node.Port, User: access.Node.User, HostKeyFingerprint: status.NodeHostKeyFingerprint,
				Jump: &stationv1alpha1.NodeSSHHop{Address: status.Entry.Address, Port: access.Entry.Port, User: access.Entry.User, HostKeyFingerprint: status.Entry.HostKeyFingerprint, Via: status.Entry.Via}}},
	}
	if kept != "" {
		operation.Annotations[robotKeptOperation] = kept
	}
	if offline {
		operation.Annotations[robotOfflineOperation] = "true"
	}
	for err := r.Client.Create(ctx, operation); err != nil; err = r.Client.Create(ctx, operation) {
		if !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("start the join of Machine %s: %w", machine.Name, err)
		}
		joined := &stationv1alpha1.NodeOperation{}
		if err := r.Reader.Get(ctx, client.ObjectKeyFromObject(operation), joined); err != nil {
			return fmt.Errorf("read the join of Machine %s: %w", machine.Name, err)
		}
		// This request joined the machine already, as a node removed since:
		// it is spent, and the machine waits to be admitted again.
		if joined.Status.Phase == "Succeeded" && AdmissionNodeRemoved(admission) {
			status.Phase, status.ClusterID, status.NodeName, status.Operation = stationv1alpha1.MachineDiscovered, "", "", ""
			status.Problem, status.Message = "", "its node was removed; admit it again to join"
			return nil
		}
		if operation.Name != operationName || joined.Spec.RequestID == requestID && !joined.CreationTimestamp.Before(&machine.CreationTimestamp) {
			break // this request's own, made by a pass before
		}
		// Another request's record under this name, or an earlier Machine's of the same name: the Machine was
		// made anew since (its generations begin again) and its earlier operations stayed. Following it would
		// take that request's end for this one's, so this request gets a name of its own, the same at every pass:
		// a pass whose status was not written finds the operation it made.
		operation.Name += "-" + string(machine.UID)
	}
	status.Phase, status.Operation, status.Problem, status.Message = stationv1alpha1.MachineAdmitted, operation.Name, "", ""
	return nil
}

// held answers for a joined robot that passes between its vendor and RLark.
// It keeps the key its entry device left the factory with, and held by its
// vendor it has no kubelet that says what node it is: it is not looked at
// anew. Asked since to change hands, it begins to.
func (r *MachineReconciler) held(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace string, admission *stationv1alpha1.NodeAdmission) (bool, error) {
	status, admit := &machine.Status, machine.Spec.Admit
	// An operation that is gone (its record cleaned up) says nothing of who holds the robot: its NodeAdmission does.
	operation := &stationv1alpha1.NodeOperation{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.Operation}, operation); err != nil && !apierrors.IsNotFound(err) {
		return true, fmt.Errorf("read NodeOperation %s: %w", status.Operation, err)
	}
	holder := operation.Spec.Holder
	if holder == "" && admission == nil {
		return true, fmt.Errorf("NodeAdmission %s of joined Machine %s is missing", status.NodeName, machine.Name)
	}
	if admission != nil {
		holder = cmp.Or(holder, admission.Spec.Labels[RobotHolderLabel])
	}
	if holder == "" || admission != nil && AdmissionNodeRemoved(admission) {
		return false, nil
	}
	// Returned without the robot, which answers again (HeldRobotReconciler took the Machine's offline back):
	// its owed handover is a return of its own.
	owed := admission != nil && admission.Annotations[HandoverOwedAnnotation] != ""
	if holder == admit.Holder && (holder != RobotHeldVendor || admit.Offline || !owed) {
		return true, nil
	}
	return true, r.startJoin(ctx, machine, class, namespace, admit.RequestedBy)
}

// follow says on the Machine how its join goes.
func (r *MachineReconciler) follow(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace, ownKey string) (reconcile.Result, error) {
	status := &machine.Status
	operation := &stationv1alpha1.NodeOperation{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.Operation}, operation); apierrors.IsNotFound(err) {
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
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, admission); err != nil {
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
			status.Entry.HostKeyFingerprint = entryLoginKey(machine, ownKey)
			return reconcile.Result{}, r.startJoin(ctx, machine, class, namespace, machine.Spec.Admit.RequestedBy)
		}
		status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, "the join stopped"
		for _, condition := range operation.Status.Conditions {
			if condition.Type != "Progressing" {
				continue
			}
			status.Message = condition.Message
			if slices.Contains([]string{stationv1alpha1.MachineCredentialRejected, stationv1alpha1.MachineHostKeyChanged, stationv1alpha1.MachineNodeCredentialRejected, stationv1alpha1.MachineNodeHostKeyChanged, stationv1alpha1.MachineEntryUnreachable, stationv1alpha1.MachineNodeUnreachable, stationv1alpha1.MachineHubUnreachable}, condition.Reason) {
				status.Problem = condition.Reason
			}
		}
	default:
		status.Problem, status.Message = "", ""
	}
	return reconcile.Result{}, nil
}
