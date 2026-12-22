package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	// MachineLabel is on the NodeOperation that joins a Machine, and on the
	// Server NodeJoin the Gateway makes for it, and names the Machine.
	MachineLabel = "station.rlark.io/machine"
	// machineRequestAnnotation is, on that NodeOperation, the generation of
	// the Machine it was made for: a request made anew gets a new operation.
	machineRequestAnnotation = "station.rlark.io/machine-generation"
	// machineLabelsAnnotation lists, on a NodeAdmission, the labels its
	// machine has values of its own for; the class does not put them back.
	machineLabelsAnnotation = "station.rlark.io/machine-labels"
	// A machine that waits to be admitted is looked at again this often.
	machineInspectEvery = 5 * time.Minute
	machineCandidateTTL = 7 * 24 * time.Hour
)

// ClusterNamespaces maps a registered cluster to its management namespace.
type ClusterNamespaces interface {
	Namespace(ctx context.Context, clusterID string) (string, error)
}

// MachineReconciler takes a Machine from being seen on its site's network to
// being a node: it reads what the machine is, and once an administrator has
// admitted it gives it the next name of its class, a NodeAdmission and the
// NodeOperation that joins it, and says on the Machine how that goes.
type MachineReconciler struct {
	Client    client.Client
	Reader    client.Reader
	Inspector MachineInspector
	Clusters  ClusterNamespaces
	// Namespace is where the Machines are.
	Namespace string
	Now       func() time.Time
}

func (r *MachineReconciler) SetupWithManager(mgr manager.Manager) error {
	ofMachine := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
		if name := object.GetLabels()[MachineLabel]; name != "" {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: r.Namespace, Name: name}}}
		}
		return nil
	})
	return ctrl.NewControllerManagedBy(mgr).Named("machine").
		For(&stationv1alpha1.Machine{}).
		Watches(&stationv1alpha1.NodeOperation{}, ofMachine).
		Watches(&rlarkv1alpha1.NodeJoin{}, ofMachine).
		// A class changes when an administrator enters its passwords: its machines are looked at anew.
		Watches(&stationv1alpha1.NodeClass{}, handler.EnqueueRequestsFromMapFunc(r.ofClass)).
		Watches(&stationv1alpha1.RobotModel{}, handler.EnqueueRequestsFromMapFunc(r.ofRobotModel)).
		// A node's removal marks its admission: its machine can be admitted again.
		Watches(&stationv1alpha1.NodeAdmission{}, handler.EnqueueRequestsFromMapFunc(r.ofAdmission)).
		Watches(&stationv1alpha1.NetworkEnrollment{}, handler.EnqueueRequestsFromMapFunc(r.ofEnrollment)).
		WithOptions(controller.Options{MaxConcurrentReconciles: 128}).
		Complete(r)
}

func (r *MachineReconciler) ofClass(ctx context.Context, class client.Object) []reconcile.Request {
	return r.machinesWhere(ctx, func(machine *stationv1alpha1.Machine) bool {
		return machineClassName(machine) == class.GetName()
	})
}

func (r *MachineReconciler) ofRobotModel(ctx context.Context, object client.Object) []reconcile.Request {
	classes := &stationv1alpha1.NodeClassList{}
	if err := r.Reader.List(ctx, classes); err != nil {
		return nil
	}
	classNames := map[string]struct{}{}
	for i := range classes.Items {
		_, model := effectiveNodeClassIdentity(&classes.Items[i])
		if model == object.GetName() {
			classNames[classes.Items[i].Name] = struct{}{}
		}
	}
	return r.machinesWhere(ctx, func(machine *stationv1alpha1.Machine) bool {
		_, referenced := classNames[machineClassName(machine)]
		return referenced
	})
}

func machineClassName(machine *stationv1alpha1.Machine) string {
	if machine.Spec.Admit != nil && machine.Spec.Admit.NodeClass != "" {
		return machine.Spec.Admit.NodeClass
	}
	return machine.Spec.NodeClass
}

func (r *MachineReconciler) ofAdmission(ctx context.Context, object client.Object) []reconcile.Request {
	admission := object.(*stationv1alpha1.NodeAdmission)
	return r.machinesWhere(ctx, func(machine *stationv1alpha1.Machine) bool {
		return admission.Spec.Serial != "" && machine.Status.Serial == admission.Spec.Serial ||
			machine.Status.ClusterID == admission.Spec.ClusterID && machine.Status.NodeName == admission.Name
	})
}

func (r *MachineReconciler) ofEnrollment(ctx context.Context, object client.Object) []reconcile.Request {
	enrollment := object.(*stationv1alpha1.NetworkEnrollment)
	return r.machinesWhere(ctx, func(machine *stationv1alpha1.Machine) bool {
		return machine.Status.ClusterID == enrollment.Spec.ClusterID && machine.Status.NodeName == enrollment.Name
	})
}

func (r *MachineReconciler) machinesWhere(ctx context.Context, match func(*stationv1alpha1.Machine) bool) []reconcile.Request {
	// Every event of a watched kind maps through here: read the Machines from the cache, not the API.
	machines := &stationv1alpha1.MachineList{}
	if err := r.Client.List(ctx, machines, client.InNamespace(r.Namespace)); err != nil {
		return nil
	}
	var requests []reconcile.Request
	for i := range machines.Items {
		if match(&machines.Items[i]) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&machines.Items[i])})
		}
	}
	return requests
}

func (r *MachineReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	machine := &stationv1alpha1.Machine{}
	if err := r.Reader.Get(ctx, req.NamespacedName, machine); apierrors.IsNotFound(err) {
		return reconcile.Result{}, nil
	} else if err != nil {
		return reconcile.Result{}, fmt.Errorf("read Machine: %w", err)
	}
	if r.candidateExpired(machine) {
		return r.collectCandidate(ctx, machine)
	}
	before := machine.DeepCopy()
	result, err := r.reconcile(ctx, machine)
	if !reflect.DeepEqual(before.Status, machine.Status) {
		if patchErr := r.Client.Status().Patch(ctx, machine, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); patchErr != nil && !apierrors.IsNotFound(patchErr) {
			return reconcile.Result{}, fmt.Errorf("write Machine status: %w", patchErr)
		}
	}
	return result, err
}

// candidateExpired: nobody classified, admitted or joined the machine, and no scan has seen it for machineCandidateTTL.
func (r *MachineReconciler) candidateExpired(machine *stationv1alpha1.Machine) bool {
	spec, status := &machine.Spec, &machine.Status
	untouched := spec.Source == "Discovery" && spec.NodeClass == "" && spec.Admit == nil &&
		status.NodeJoin == nil && status.Operation == "" && status.NodeName == "" &&
		(status.Phase == "" || status.Phase == stationv1alpha1.MachineDiscovered)
	seen := machine.CreationTimestamp
	if status.Entry.LastSeen != nil {
		seen = *status.Entry.LastSeen
	}
	return untouched && !machine.CreationTimestamp.IsZero() && !r.Now().Before(seen.Add(machineCandidateTTL))
}

// reconcile answers for a machine as far as nobody has to log in to it.
func (r *MachineReconciler) reconcile(ctx context.Context, machine *stationv1alpha1.Machine) (reconcile.Result, error) {
	status := &machine.Status
	if err := r.observeMachineIdentity(ctx, machine); err != nil {
		return reconcile.Result{}, err
	}
	if machine.Spec.Admit != nil && machine.Spec.Admit.Type == stationv1alpha1.MachineCategoryServer || status.NodeJoin != nil {
		return reconcile.Result{RequeueAfter: machineInspectEvery}, r.projectNodeJoin(ctx, machine)
	}
	className := machineClassName(machine)
	if className == "" {
		// An unclassified candidate is only a sighting. It must never cause
		// station-controller to try shared robot credentials against it.
		if status.Phase == "" {
			status.Phase = stationv1alpha1.MachineDiscovered
		}
		status.Problem, status.Message = "", ""
		return reconcile.Result{RequeueAfter: machineCandidateTTL}, nil
	}
	class, problem, message, err := r.class(ctx, machine, className)
	if err != nil {
		return reconcile.Result{}, err
	}
	if problem != "" {
		status.Problem, status.Message = problem, message
		return reconcile.Result{}, nil
	}
	node, err := r.nodeOf(ctx, status)
	if err != nil {
		return reconcile.Result{}, err
	}
	if requestID := machine.Spec.RejoinRequestID; requestID != "" && requestID != status.RejoinRequestID {
		return reconcile.Result{}, r.rejoin(ctx, machine, class, node)
	}
	// Station API creates a Machine and then says where it saw it.
	if status.Entry.Address == "" {
		return reconcile.Result{}, nil
	}
	return r.reconcileSeen(ctx, machine, class, node)
}

// reconcileSeen takes a machine of a class, seen at an address, on from where it is: it follows its join, leaves a
// joined one alone, and inspects and admits the others.
func (r *MachineReconciler) reconcileSeen(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, node machineNode) (reconcile.Result, error) {
	status, factory := &machine.Status, class.Spec.Discovery.HostKeyFingerprints
	useOwnEntryKey(status, factory, node.ownKey)
	factoryKey := slices.Contains(factory, status.Entry.HostKeyFingerprint)
	showsLoginKey := status.Entry.HostKeyFingerprint == entryLoginKey(machine, node.ownKey)
	switch status.Phase {
	case stationv1alpha1.MachineAdmitted:
		return r.follow(ctx, machine, class, node)
	case stationv1alpha1.MachineJoined:
		if done, err := r.joined(ctx, machine, class, node, factoryKey && showsLoginKey); done || err != nil {
			if status.Phase == stationv1alpha1.MachineJoined {
				// It stays joined and nobody looks at it anew: a problem its class had goes here once the class is repaired.
				status.Problem, status.Message = "", ""
			}
			return reconcile.Result{}, err
		}
	}

	if !showsLoginKey {
		status.Phase, status.InspectedAt = stationv1alpha1.MachineDiscovered, nil
		status.Problem, status.Message = stationv1alpha1.MachineHostKeyChanged, "the machine no longer shows the key it was admitted with; admit it again if it is the same machine"
		return reconcile.Result{}, nil
	}
	if refusedAsStranger(machine) {
		return reconcile.Result{}, nil
	}
	if r.needsInspection(machine) {
		if done, result, err := r.inspect(ctx, machine, class, node.ownKey, factoryKey); done {
			return result, err
		}
	}
	if status.Problem != "" || machine.Spec.Admit == nil {
		return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
	}
	return r.admit(ctx, machine, class)
}

// refusedAsStranger: a machine no class recognises that refused a password of the class may be a stranger: it is not
// offered it again until an administrator admits it anew.
func refusedAsStranger(machine *stationv1alpha1.Machine) bool {
	status, admit := &machine.Status, machine.Spec.Admit
	refused := status.Problem == stationv1alpha1.MachineCredentialRejected || status.Problem == stationv1alpha1.MachineNodeCredentialRejected
	unrecognised := admit != nil && admit.HostKeyFingerprint != ""
	return refused && unrecognised && status.InspectedAt != nil && !status.InspectedAt.Before(&admit.RequestedAt)
}

// useOwnEntryKey: a machine whose entry device was given keys of its own when
// it joined is known by the key its NodeAdmission records, whatever key was
// last written of it; one turned away for showing a key is looked at by that
// one again. A joined machine written with its class's factory key is looked
// at by that key: set up anew, it shows it.
func useOwnEntryKey(status *stationv1alpha1.MachineStatus, factory []string, ownKey string) {
	if ownKey == "" || ownKey == status.Entry.HostKeyFingerprint {
		return
	}
	joined := status.Phase == stationv1alpha1.MachineJoined && !slices.Contains(factory, status.Entry.HostKeyFingerprint)
	if joined || status.Problem == stationv1alpha1.MachineHostKeyChanged {
		status.Entry.HostKeyFingerprint, status.InspectedAt = ownKey, nil
	}
}

// joined answers for a joined machine; done unless it is to be looked at
// anew: its node was removed, or it shows its factory's key again (set up anew).
func (r *MachineReconciler) joined(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, node machineNode, showsFactoryKey bool) (bool, error) {
	status := &machine.Status
	if admit := machine.Spec.Admit; admit != nil && admit.Holder != "" && status.Operation != "" {
		if done, err := r.held(ctx, machine, class, node); done || err != nil {
			return true, err
		}
	}
	if node.admission != nil && AdmissionNodeRemoved(node.admission) {
		// It can be admitted again.
		noNode(status)
		status.InspectedAt = nil
		return false, nil
	}
	if !showsFactoryKey {
		return true, nil
	}
	status.InspectedAt = nil
	return false, nil
}

// noNode: the machine is no node, nor becoming one.
func noNode(status *stationv1alpha1.MachineStatus) {
	status.Phase, status.ClusterID, status.NodeName, status.Operation = stationv1alpha1.MachineDiscovered, "", "", ""
}

// class reads a Machine's class, and says why the Machine cannot be admitted
// with it if it cannot.
func (r *MachineReconciler) class(ctx context.Context, machine *stationv1alpha1.Machine, name string) (*stationv1alpha1.NodeClass, string, string, error) {
	class := &stationv1alpha1.NodeClass{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Name: name}, class); apierrors.IsNotFound(err) {
		return nil, stationv1alpha1.MachineClassIncomplete, "NodeClass " + name + " does not exist", nil
	} else if err != nil {
		return nil, "", "", fmt.Errorf("read NodeClass %s: %w", name, err)
	}
	if registered, err := robotModelRegistered(ctx, r.Reader, class.Spec.Model); err != nil {
		return nil, "", "", fmt.Errorf("validate RobotModel for NodeClass %s: %w", name, err)
	} else if !registered {
		return nil, stationv1alpha1.MachineUnknownModel, name + " refers to an unregistered RobotModel", nil
	}
	kind, model := effectiveNodeClassIdentity(class)
	admit := machine.Spec.Admit
	switch {
	case kind == string(stationv1alpha1.MachineCategoryServer):
		return nil, stationv1alpha1.MachineClassIncomplete, "Server classes are not joined through Machine admission", nil
	case admit != nil && admit.Type == stationv1alpha1.MachineCategoryRobot && kind != string(stationv1alpha1.MachineCategoryRobot):
		return nil, stationv1alpha1.MachineClassIncomplete, "the selected NodeClass is not a Robot class", nil
	case admit != nil && admit.Model != "" && model != "" && admit.Model != model:
		return nil, stationv1alpha1.MachineUnknownModel, "the selected model does not match the NodeClass model", nil
	case class.Spec.Access == nil || class.Spec.Discovery == nil:
		return nil, stationv1alpha1.MachineClassIncomplete, "NodeClass " + name + " declares no access or no discovery", nil
	}
	return class, "", "", nil
}

// inspect logs in to the machine and says on it what it is; done when the
// pass ends with what it found.
func (r *MachineReconciler) inspect(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, ownKey string, factoryKey bool) (bool, reconcile.Result, error) {
	status := &machine.Status
	seen, err := r.Inspector.Inspect(ctx, class.Name, MachineAddress{Entry: status.Entry.Address, EntryHostKey: status.Entry.HostKeyFingerprint, Via: status.Entry.Via, NodeHostKey: status.NodeHostKeyFingerprint})
	if seen.Serial != "" {
		status.Serial = seen.Serial
	}
	if err != nil {
		result, err := r.inspectionFailed(machine, class, ownKey, err)
		return true, result, err
	}
	now := metav1.NewTime(r.Now())
	status.InspectedAt = &now
	status.NodeHostKeyFingerprint, status.BodySerial, status.Problem, status.Message = seen.NodeHostKey, seen.BodySerial, "", ""
	return r.settle(ctx, machine, class, seen, factoryKey)
}

// inspectionFailed says on the machine why nobody could log in to it, and when that is tried again.
func (r *MachineReconciler) inspectionFailed(machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, ownKey string, err error) (reconcile.Result, error) {
	status := &machine.Status
	problem, message := machineProblem(err), fmt.Sprintf("%v; a hub last saw the machine at %s", err, status.Entry.LastSeen.UTC().Format(time.RFC3339))
	// A fault that is not the machine's is said and tried again; the machine has not been looked at. It is
	// said when it starts: a write queues the Machine again at once, past the backoff, and the text of a
	// dial's fault differs at each try.
	if problem == "" || problem == stationv1alpha1.MachineHubUnreachable {
		if problem = cmp.Or(problem, stationv1alpha1.MachineInspectFailed); status.Problem != problem {
			status.Problem, status.Message = problem, message
		}
		return reconcile.Result{}, fmt.Errorf("inspect Machine %s: %w", machine.Name, err)
	}
	// A machine of a node that shows the key its admission records, or
	// its class's factory key (set up anew), is that machine: it is
	// known by the key it shows and looked at again.
	var mismatch *SSHHostKeyMismatchError
	if problem == stationv1alpha1.MachineHostKeyChanged && status.NodeName != "" && errors.As(err, &mismatch) &&
		(mismatch.Received == ownKey || slices.Contains(class.Spec.Discovery.HostKeyFingerprints, mismatch.Received)) {
		status.Entry.HostKeyFingerprint, status.InspectedAt, status.Problem, status.Message = mismatch.Received, nil, "", ""
		return reconcile.Result{Requeue: true}, nil
	}
	now := metav1.NewTime(r.Now())
	status.Phase, status.Problem, status.Message, status.InspectedAt = stationv1alpha1.MachineDiscovered, problem, message, &now
	return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
}

// needsInspection: a machine with a problem is looked at again when it is
// asked for anew, not at every sighting; one that waits for another machine
// with its serial to go, for its class's passwords, or for a fault that is not
// its own to pass, at every sighting.
func (r *MachineReconciler) needsInspection(machine *stationv1alpha1.Machine) bool {
	status, admit := &machine.Status, machine.Spec.Admit
	retried := []string{stationv1alpha1.MachineDuplicateSerial, stationv1alpha1.MachineAccessUnconfigured, stationv1alpha1.MachineHubUnreachable, stationv1alpha1.MachineInspectFailed}
	return status.InspectedAt == nil || r.Now().Sub(status.InspectedAt.Time) >= machineInspectEvery || slices.Contains(retried, status.Problem) ||
		admit != nil && status.Problem != "" && status.InspectedAt.Before(&admit.RequestedAt)
}

// machineNode is the node a machine is: its cluster's namespace, its NodeAdmission (nil when there is none), and the
// key its entry device was given when it joined, as the admission records it.
type machineNode struct {
	namespace string
	admission *stationv1alpha1.NodeAdmission
	ownKey    string
}

// nodeOf reads the node the machine is, if it is one.
func (r *MachineReconciler) nodeOf(ctx context.Context, status *stationv1alpha1.MachineStatus) (machineNode, error) {
	if status.NodeName == "" {
		return machineNode{}, nil
	}
	namespace, err := r.Clusters.Namespace(ctx, status.ClusterID)
	if err != nil {
		return machineNode{}, fmt.Errorf("resolve cluster %s: %w", status.ClusterID, err)
	}
	admission := &stationv1alpha1.NodeAdmission{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, admission); apierrors.IsNotFound(err) {
		return machineNode{namespace: namespace}, nil
	} else if err != nil {
		return machineNode{}, fmt.Errorf("read NodeAdmission %s: %w", status.NodeName, err)
	}
	return machineNode{namespace: namespace, admission: admission, ownKey: admission.Annotations[EntryHostKeyAnnotation]}, nil
}
