package controller

import (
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

// startJoin starts the join of the admission the Machine has at this generation.
func (p machinePass) startJoin(ctx context.Context, namespace, requestedBy string) error {
	generation := strconv.FormatInt(p.machine.Generation, 10)
	join := stationv1alpha1.NodeOperationSpec{RequestID: p.machine.Name + "-" + generation, RequestedBy: requestedBy}
	if p.machine.Spec.Admit != nil {
		join.Holder = p.machine.Spec.Admit.Holder
	}
	return p.startOperation(ctx, namespace, "join-"+p.machine.Status.NodeName+"-"+generation, join)
}

// startOperation starts a join, which says what asked for it, who is to hold the machine (empty leaves it with the one
// it has) and, for a rejoin, of which Node instance it is.
func (p machinePass) startOperation(ctx context.Context, namespace, name string, join stationv1alpha1.NodeOperationSpec) error {
	status := &p.machine.Status
	admission, err := readAdmission(ctx, p.Reader, namespace, status.NodeName)
	if err != nil {
		return err
	}
	join = p.operationSpec(join, admission)
	if join.Action == stationv1alpha1.NodeOperationJoin && join.Holder == stationv1alpha1.RobotHeldVendor {
		if err := setRobotHolder(ctx, p.Reader, p.Client, client.ObjectKeyFromObject(admission), join.Holder); err != nil {
			return err
		}
	}
	operation := &stationv1alpha1.NodeOperation{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name,
			Labels:      map[string]string{stationv1alpha1.MachineLabel: p.machine.Name},
			Annotations: map[string]string{stationv1alpha1.MachineRequestAnnotation: strconv.FormatInt(p.machine.Generation, 10)},
		},
		Spec: join,
	}
	spent, err := p.createOperation(ctx, operation, AdmissionNodeRemoved(admission))
	if err != nil {
		return err
	}
	if spent {
		noNode(status)
		status.SetProblem("", "its node was removed; admit it again to join")
		return nil
	}
	status.Phase, status.Operation = stationv1alpha1.MachineAdmitted, operation.Name
	status.ClearProblem()
	return nil
}

// operationSpec completes a join with what the Machine says, and makes it what brings the machine to the one who is to
// hold it: a robot RLark holds, or whose handover is owed, is returned to its vendor; any other machine is joined.
func (p machinePass) operationSpec(
	join stationv1alpha1.NodeOperationSpec, admission *stationv1alpha1.NodeAdmission,
) stationv1alpha1.NodeOperationSpec {
	status, entry := &p.machine.Status, &p.machine.Status.Entry
	join.Action, join.NodeClass = stationv1alpha1.NodeOperationJoin, p.class.Name
	join.ClusterID, join.NodeName, join.Admission = status.ClusterID, status.NodeName, status.NodeName
	join.SSH = &stationv1alpha1.NodeSSHConnection{
		NodeSSHEndpoint: stationv1alpha1.NodeSSHEndpoint{HostKeyFingerprint: status.NodeHostKeyFingerprint},
		Jump: &stationv1alpha1.NodeSSHHop{
			NodeSSHEndpoint: stationv1alpha1.NodeSSHEndpoint{Address: entry.Address, HostKeyFingerprint: entry.HostKeyFingerprint},
			Via:             entry.Via,
		},
	}
	switch join.Holder {
	case stationv1alpha1.RobotHeldRLark: // it is RLark's once the vendor's software lets go (Idle, Resume)
		join.Kept = admission.Annotations[RobotKeptAnnotation] != ""
	case stationv1alpha1.RobotHeldVendor:
		owed := admission.Annotations[HandoverOwedAnnotation] != ""
		if owed || admission.Spec.Labels[stationv1alpha1.RobotHolderLabel] == stationv1alpha1.RobotHeldRLark {
			// It is the vendor's once RLark has let go (Hold); without the robot, what is done on it is owed, and
			// done by a return of its own once it answers.
			join.Action, join.Offline = stationv1alpha1.NodeOperationReturn, p.machine.Spec.Admit.Offline && !owed
		}
	}
	return join
}

// createOperation creates the operation of a request, unless a pass before made it. The request is spent when it
// joined the machine already, as a node removed since: the machine waits to be admitted again.
func (p machinePass) createOperation(
	ctx context.Context, operation *stationv1alpha1.NodeOperation, nodeRemoved bool,
) (spent bool, err error) {
	// The first name may be another request's, or an earlier Machine's of the same name, whose generations began at one
	// too: following that operation would take its end for this one's. The second name is this Machine's own, the same
	// at every pass: one whose status was not written finds the operation it made.
	for _, name := range []string{operation.Name, operation.Name + "-" + string(p.machine.UID)} {
		operation.Name = name
		if err := p.Client.Create(ctx, operation); err == nil {
			return false, nil
		} else if !apierrors.IsAlreadyExists(err) {
			return false, fmt.Errorf("start the join of Machine %s: %w", p.machine.Name, err)
		}
		existing, err := readOperation(ctx, p.Reader, operation.Namespace, name)
		if err != nil {
			return false, err
		}
		if nodeRemoved && existing.Status.Phase == stationv1alpha1.NodeOperationSucceeded {
			return true, nil
		}
		ofEarlierMachine := existing.CreationTimestamp.Before(&p.machine.CreationTimestamp)
		if !ofEarlierMachine && existing.Spec.RequestID == operation.Spec.RequestID {
			return false, nil
		}
	}
	return false, fmt.Errorf("start the join of Machine %s: NodeOperation %s is of another request", p.machine.Name, operation.Name)
}

// joinedStep is what is next for a machine that joined.
type joinedStep int

const (
	stayJoined joinedStep = iota
	// changeHands: it is to go to the other one of its vendor and RLark, or its handover to its vendor is owed and can
	// be done now.
	changeHands
	// lookAnew: its node was removed, or it was set up anew.
	lookAnew
)

// nextOfJoined is the next step of a joined machine. A robot that passes between its vendor and RLark is not looked at
// anew for the key it shows: its entry device keeps its factory's, and held by its vendor it has no kubelet that says
// what node it is.
func (p machinePass) nextOfJoined(ctx context.Context, setUpAnew bool) (joinedStep, error) {
	holder, err := p.holderOf(ctx)
	if err != nil {
		return stayJoined, err
	}
	// Returned without the robot, which answers again (HeldRobotReconciler took the Machine's offline back):
	// its owed handover is a return of its own.
	owed := p.node.admission != nil && p.node.admission.Annotations[HandoverOwedAnnotation] != ""
	admit := p.machine.Spec.Admit
	switch {
	case p.node.removed(), holder == "" && setUpAnew:
		return lookAnew, nil
	case holder == "":
		return stayJoined, nil
	case holder != admit.Holder, owed && holder == stationv1alpha1.RobotHeldVendor && !admit.Offline:
		return changeHands, nil
	}
	return stayJoined, nil
}

// holderOf is who holds a joined machine: whom its last operation gave it to, or else who its NodeAdmission says;
// empty for one that does not change hands.
func (p machinePass) holderOf(ctx context.Context) (string, error) {
	if admit := p.machine.Spec.Admit; admit == nil || admit.Holder == "" {
		return "", nil
	}
	// The Machine names no operation once it was found anew to be the node it is, as after a withdrawn change of hands,
	// and may name one whose record was cleaned up: neither says who holds the robot, its NodeAdmission does.
	if name := p.machine.Status.Operation; name != "" {
		operation, err := orNone(readOperation(ctx, p.Reader, p.node.namespace, name))
		if err != nil {
			return "", err
		}
		if operation != nil && operation.Spec.Holder != "" {
			return operation.Spec.Holder, nil
		}
	}
	if p.node.admission == nil {
		return "", fmt.Errorf("NodeAdmission %s of joined Machine %s is missing", p.machine.Status.NodeName, p.machine.Name)
	}
	return p.node.admission.Spec.Labels[stationv1alpha1.RobotHolderLabel], nil
}

// follow says on the Machine how its join goes, and starts one that stopped and was asked for again, by loginKey.
func (p machinePass) follow(ctx context.Context, loginKey string) (reconcile.Result, error) {
	status := &p.machine.Status
	operation, err := orNone(readOperation(ctx, p.Reader, p.node.namespace, status.Operation))
	if err != nil {
		return reconcile.Result{}, err
	}
	if operation == nil {
		// Its join was taken away; the machine is looked at anew.
		status.Phase, status.Operation, status.InspectedAt = stationv1alpha1.MachineDiscovered, "", nil
		return reconcile.Result{Requeue: true}, nil
	}
	switch operation.Status.Phase {
	case stationv1alpha1.NodeOperationSucceeded:
		// Read after the operation: its last stage may have just recorded the entry device's new key.
		admission, err := readAdmission(ctx, p.Reader, p.node.namespace, status.NodeName)
		if err != nil {
			return reconcile.Result{}, err
		}
		if key := admission.Annotations[stationv1alpha1.EntryHostKeyAnnotation]; key != "" {
			status.Entry.HostKeyFingerprint = key
		}
		status.Phase = stationv1alpha1.MachineJoined
		status.ClearProblem()
	case stationv1alpha1.NodeOperationBlocked:
		// Asked for again since: the stopped join gives way to a new one. A rejoin's operation is of the
		// generation it was asked at too, so a change of hands asked after it stopped replaces it.
		generation := strconv.FormatInt(p.machine.Generation, 10)
		if p.machine.Spec.Admit != nil && operation.Annotations[stationv1alpha1.MachineRequestAnnotation] != generation {
			if err := deleteRecord(ctx, p.Client, "remove the stopped NodeOperation "+operation.Name, operation); err != nil {
				return reconcile.Result{}, err
			}
			status.Entry.HostKeyFingerprint = loginKey
			return reconcile.Result{}, p.startJoin(ctx, p.node.namespace, p.machine.Spec.Admit.RequestedBy)
		}
		status.SetProblem(stoppedJoin(operation))
	default:
		status.ClearProblem()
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
