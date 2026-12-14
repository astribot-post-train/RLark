package controller

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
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
	// A machine is on the network now if it was seen this recently.
	machinePresent = 5 * time.Minute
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
	if machine.Spec.Source == "Discovery" && machine.Spec.NodeClass == "" && machine.Spec.Admit == nil &&
		machine.Status.NodeJoin == nil && machine.Status.Operation == "" && machine.Status.NodeName == "" &&
		(machine.Status.Phase == "" || machine.Status.Phase == stationv1alpha1.MachineDiscovered) {
		expires := machine.CreationTimestamp.Add(machineCandidateTTL)
		if machine.Status.Entry.LastSeen != nil {
			expires = machine.Status.Entry.LastSeen.Add(machineCandidateTTL)
		}
		if !machine.CreationTimestamp.IsZero() && !r.Now().Before(expires) {
			return r.collectCandidate(ctx, machine)
		}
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
	namespace, admission, ownKey, err := r.admission(ctx, status)
	if err != nil {
		return reconcile.Result{}, err
	}
	if requestID := machine.Spec.RejoinRequestID; requestID != "" && requestID != status.RejoinRequestID {
		return reconcile.Result{}, r.rejoin(ctx, machine, class, namespace, admission, ownKey)
	}
	// Station API creates a Machine and then says where it saw it.
	if status.Entry.Address == "" {
		return reconcile.Result{}, nil
	}
	factory := class.Spec.Discovery.HostKeyFingerprints
	useOwnEntryKey(status, factory, ownKey)
	factoryKey := slices.Contains(factory, status.Entry.HostKeyFingerprint)
	showsLoginKey := status.Entry.HostKeyFingerprint == entryLoginKey(machine, ownKey)
	switch status.Phase {
	case stationv1alpha1.MachineAdmitted:
		return r.follow(ctx, machine, class, namespace, ownKey)
	case stationv1alpha1.MachineJoined:
		if done, err := r.joined(ctx, machine, class, namespace, admission, factoryKey && showsLoginKey); done || err != nil {
			return reconcile.Result{}, err
		}
	}

	if !showsLoginKey {
		status.Phase, status.InspectedAt = stationv1alpha1.MachineDiscovered, nil
		status.Problem, status.Message = stationv1alpha1.MachineHostKeyChanged, "the machine no longer shows the key it was admitted with; admit it again if it is the same machine"
		return reconcile.Result{}, nil
	}

	// A machine no class recognises that refused a password of the class may be a stranger: it is not offered it again
	// until an administrator admits it anew.
	if admit := machine.Spec.Admit; admit != nil && admit.HostKeyFingerprint != "" && status.InspectedAt != nil && !status.InspectedAt.Before(&admit.RequestedAt) &&
		(status.Problem == stationv1alpha1.MachineCredentialRejected || status.Problem == stationv1alpha1.MachineNodeCredentialRejected) {
		return reconcile.Result{}, nil
	}
	if r.needsInspection(machine) {
		if done, result, err := r.inspect(ctx, machine, class, ownKey, factoryKey); done {
			return result, err
		}
	}
	if status.Problem != "" || machine.Spec.Admit == nil {
		return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
	}
	return r.admit(ctx, machine, class)
}

// useOwnEntryKey: a machine whose entry device was given keys of its own when
// it joined is known by the key its NodeAdmission records, whatever key was
// last written of it; one turned away for showing a key is looked at by that
// one again. A joined machine written with its class's factory key is looked
// at by that key: set up anew, it shows it.
func useOwnEntryKey(status *stationv1alpha1.MachineStatus, factory []string, ownKey string) {
	if ownKey != "" && ownKey != status.Entry.HostKeyFingerprint &&
		(status.Phase == stationv1alpha1.MachineJoined && !slices.Contains(factory, status.Entry.HostKeyFingerprint) || status.Problem == stationv1alpha1.MachineHostKeyChanged) {
		status.Entry.HostKeyFingerprint, status.InspectedAt = ownKey, nil
	}
}

// joined answers for a joined machine; done unless it is to be looked at
// anew: its node was removed, or it shows its factory's key again (set up anew).
func (r *MachineReconciler) joined(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace string, admission *stationv1alpha1.NodeAdmission, showsFactoryKey bool) (bool, error) {
	status := &machine.Status
	if admit := machine.Spec.Admit; admit != nil && admit.Holder != "" && status.Operation != "" {
		if done, err := r.held(ctx, machine, class, namespace, admission); done || err != nil {
			return true, err
		}
	}
	if admission != nil && AdmissionNodeRemoved(admission) {
		// It can be admitted again.
		status.Phase, status.ClusterID, status.NodeName, status.Operation, status.InspectedAt = stationv1alpha1.MachineDiscovered, "", "", "", nil
		return false, nil
	}
	if !showsFactoryKey {
		return true, nil
	}
	status.InspectedAt = nil
	return false, nil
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
	if registered, err := robotModelRegistered(ctx, r.Reader, class); err != nil {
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
		problem, message := machineProblem(err), fmt.Sprintf("%v; a hub last saw the machine at %s", err, status.Entry.LastSeen.UTC().Format(time.RFC3339))
		// A fault that is not the machine's is said and tried again; the machine has not been looked at. It is
		// said when it starts: a write queues the Machine again at once, past the backoff, and the text of a
		// dial's fault differs at each try.
		if problem == "" || problem == stationv1alpha1.MachineHubUnreachable {
			if problem = cmp.Or(problem, stationv1alpha1.MachineInspectFailed); status.Problem != problem {
				status.Problem, status.Message = problem, message
			}
			return true, reconcile.Result{}, fmt.Errorf("inspect Machine %s: %w", machine.Name, err)
		}
		// A machine of a node that shows the key its admission records, or
		// its class's factory key (set up anew), is that machine: it is
		// known by the key it shows and looked at again.
		var mismatch *SSHHostKeyMismatchError
		if problem == stationv1alpha1.MachineHostKeyChanged && status.NodeName != "" && errors.As(err, &mismatch) && (mismatch.Received == ownKey || slices.Contains(class.Spec.Discovery.HostKeyFingerprints, mismatch.Received)) {
			status.Entry.HostKeyFingerprint, status.InspectedAt, status.Problem, status.Message = mismatch.Received, nil, "", ""
			return true, reconcile.Result{Requeue: true}, nil
		}
		now := metav1.NewTime(r.Now())
		status.Phase, status.Problem, status.Message, status.InspectedAt = stationv1alpha1.MachineDiscovered, problem, message, &now
		return true, reconcile.Result{RequeueAfter: machineInspectEvery}, nil
	}
	now := metav1.NewTime(r.Now())
	status.InspectedAt = &now
	status.NodeHostKeyFingerprint, status.BodySerial, status.Problem, status.Message = seen.NodeHostKey, seen.BodySerial, "", ""
	return r.settle(ctx, machine, class, seen, factoryKey)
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

// settle places a machine that has just been inspected among the others:
// one machine per serial, and a machine that is a node already is that node.
func (r *MachineReconciler) settle(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, seen MachineInspection, factoryKey bool) (bool, reconcile.Result, error) {
	status := &machine.Status
	others := &stationv1alpha1.MachineList{}
	if err := r.Reader.List(ctx, others, client.InNamespace(machine.Namespace)); err != nil {
		return true, reconcile.Result{}, fmt.Errorf("list Machines: %w", err)
	}
	for i := range others.Items {
		other := &others.Items[i]
		if other.Name == machine.Name || other.Status.Serial != status.Serial {
			continue
		}
		sameScan := status.Entry.DiscoveryScanID != "" && other.Status.Entry.DiscoveryScanID == status.Entry.DiscoveryScanID
		recentInterval := status.Entry.DiscoveryScanID == "" && other.Status.Entry.LastSeen != nil && r.Now().Sub(other.Status.Entry.LastSeen.Time) < machinePresent
		if !sameScan && !recentInterval && (other.Spec.Admit != nil || other.Status.NodeName != "") && machine.Spec.Admit == nil && machine.Status.NodeName == "" &&
			(other.Status.NodeHostKeyFingerprint == "" || other.Status.NodeHostKeyFingerprint == seen.NodeHostKey) {
			// An admitted or joined machine seen at a new routed address keeps its own
			// Machine record (and holder/admission) and takes the new entry address.
			beforeOther := other.DeepCopy()
			other.Status.Entry = status.Entry
			other.Status.InspectedAt = status.InspectedAt
			other.Status.NodeHostKeyFingerprint = seen.NodeHostKey
			other.Status.BodySerial = seen.BodySerial
			if other.Status.Problem == stationv1alpha1.MachineEntryUnreachable {
				other.Status.Problem, other.Status.Message = "", ""
			}
			if err := r.Client.Status().Patch(ctx, other, client.MergeFromWithOptions(beforeOther, client.MergeFromWithOptimisticLock{})); err != nil {
				return true, reconcile.Result{}, fmt.Errorf("move Machine %s to %s: %w", other.Name, status.Entry.Address, err)
			}
			if err := r.Client.Delete(ctx, machine); err != nil && !apierrors.IsNotFound(err) {
				return true, reconcile.Result{}, fmt.Errorf("remove duplicate sighting %s of Machine %s: %w", machine.Name, other.Name, err)
			}
			return true, reconcile.Result{}, nil
		}
		if sameScan || recentInterval {
			if other.CreationTimestamp.Before(&machine.CreationTimestamp) || other.CreationTimestamp.Equal(&machine.CreationTimestamp) && other.Name < machine.Name {
				status.Phase, status.Problem, status.Message = stationv1alpha1.MachineDiscovered, stationv1alpha1.MachineDuplicateSerial, "Machine "+other.Name+" reports the same serial"
				return true, reconcile.Result{RequeueAfter: machineInspectEvery}, nil
			}
			continue
		}
		// The same machine, seen before through another device or address.
		if err := r.Client.Delete(ctx, other); err != nil && !apierrors.IsNotFound(err) {
			return true, reconcile.Result{}, fmt.Errorf("remove Machine %s, which %s is now: %w", other.Name, machine.Name, err)
		}
	}
	return r.settleNode(ctx, machine, class, seen, factoryKey)
}

// settleNode: a machine that is a node already is that node, as the
// NodeAdmission of its serial says.
func (r *MachineReconciler) settleNode(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, seen MachineInspection, factoryKey bool) (bool, reconcile.Result, error) {
	status := &machine.Status
	if seen.NodeName == "" {
		status.Phase, status.ClusterID, status.NodeName, status.Operation = stationv1alpha1.MachineDiscovered, "", "", ""
		return false, reconcile.Result{}, nil
	}
	admissions := &stationv1alpha1.NodeAdmissionList{}
	if err := r.Reader.List(ctx, admissions); err != nil {
		return true, reconcile.Result{}, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	for i := range admissions.Items {
		admission := &admissions.Items[i]
		if admission.Name != seen.NodeName || admission.Spec.Serial != "" && admission.Spec.Serial != status.Serial {
			continue
		}
		// The node was removed while the machine could not be reached: what
		// it kept of the node goes when it is admitted again.
		if AdmissionNodeRemoved(admission) {
			status.Phase, status.ClusterID, status.NodeName, status.Operation = stationv1alpha1.MachineDiscovered, "", "", ""
			return false, reconcile.Result{}, nil
		}
		if admission.Spec.Serial == "" {
			admission.Spec.Serial = status.Serial
			if err := r.Client.Update(ctx, admission); err != nil {
				return true, reconcile.Result{}, fmt.Errorf("bind NodeAdmission %s to serial %s: %w", admission.Name, status.Serial, err)
			}
		}
		status.ClusterID, status.NodeName = admission.Spec.ClusterID, admission.Name
		if !factoryKey || !class.Spec.Access.Entry.RotateHostKey {
			status.Phase = stationv1alpha1.MachineJoined
			return true, reconcile.Result{}, nil
		}
		// A node whose entry device still shows the factory's key: the join
		// finds it joined and gives the device keys of its own.
		err := r.startJoin(ctx, machine, class, admission.Namespace, "station-controller")
		return true, reconcile.Result{}, err
	}
	status.Phase, status.Problem, status.Message = stationv1alpha1.MachineDiscovered, stationv1alpha1.MachineAlreadyNode, "the machine is node "+seen.NodeName+", which has no admission for this serial"
	return true, reconcile.Result{RequeueAfter: machineInspectEvery}, nil
}

// admit gives the machine its node name and starts its join. The name bound
// to the machine's serial is its name again; a new machine takes the number it
// was admitted with, that of its body's SN where its class names one, or the
// first one of its class no admission of the cluster has. A number it cannot have is said on the Machine. Creating the
// NodeAdmission is what takes the number: of two machines that reach for the
// same one, one is told it exists and takes the next, or, numbered by its body's
// SN, the same number with -2, -3.
func (r *MachineReconciler) admit(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass) (reconcile.Result, error) {
	status, admit := &machine.Status, machine.Spec.Admit
	if class.Spec.Naming == nil {
		status.Problem, status.Message = stationv1alpha1.MachineClassIncomplete, "NodeClass "+class.Name+" declares no naming"
		return reconcile.Result{}, nil
	}
	namespace, err := r.Clusters.Namespace(ctx, admit.ClusterID)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("resolve cluster %s: %w", admit.ClusterID, err)
	}
	admissions := &stationv1alpha1.NodeAdmissionList{}
	if err := r.Reader.List(ctx, admissions, client.InNamespace(namespace)); err != nil {
		return reconcile.Result{}, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	name := ""
	for i := range admissions.Items {
		if admissions.Items[i].Spec.Serial == status.Serial {
			name = admissions.Items[i].Name
		}
	}
	number, given, fromBody := 1, admit.Number != nil, false
	if given {
		number = int(*admit.Number)
	} else if name == "" && class.Spec.Naming.BodySerial != nil {
		if status.BodySerial == "" {
			status.Problem, status.Message = stationv1alpha1.MachineBodySerialUnreadable, class.Spec.Naming.BodySerial.File+" holds no SN that ends in three digits; admit the machine again with a number"
			return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
		}
		number, _ = strconv.Atoi(status.BodySerial[len(status.BodySerial)-3:])
		fromBody = true
	}
	if problem := numberTaken(class, admissions.Items, name, number); given && problem != "" {
		status.Problem, status.Message = stationv1alpha1.MachineNumberTaken, problem
		return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
	}
	for attempt := 0; name == ""; attempt++ {
		taking, suffix := number+attempt, ""
		if fromBody {
			taking = number
			if attempt > 0 {
				suffix = fmt.Sprintf("-%d", attempt+1)
			}
		}
		candidate := fmt.Sprintf(class.Spec.Naming.NodeName, taking) + suffix
		if slices.ContainsFunc(admissions.Items, func(admission stationv1alpha1.NodeAdmission) bool { return admission.Name == candidate }) {
			continue
		}
		admission := r.newAdmission(machine, class, namespace, candidate, taking, suffix)
		if err := r.Client.Create(ctx, admission); apierrors.IsAlreadyExists(err) && !given {
			continue
		} else if err != nil {
			return reconcile.Result{}, fmt.Errorf("admit Machine %s as %s: %w", machine.Name, candidate, err)
		}
		name = candidate
	}
	status.ClusterID, status.NodeName = admit.ClusterID, name
	return reconcile.Result{}, r.startJoin(ctx, machine, class, namespace, admit.RequestedBy)
}

// admission reads the NodeAdmission of the machine's node, if it is one, and
// its cluster's namespace; the admission is nil when there is none. ownKey is
// the key its entry device was given when it joined, as the admission records it.
func (r *MachineReconciler) admission(ctx context.Context, status *stationv1alpha1.MachineStatus) (namespace string, admission *stationv1alpha1.NodeAdmission, ownKey string, err error) {
	if status.NodeName == "" {
		return "", nil, "", nil
	}
	if namespace, err = r.Clusters.Namespace(ctx, status.ClusterID); err != nil {
		return "", nil, "", fmt.Errorf("resolve cluster %s: %w", status.ClusterID, err)
	}
	admission = &stationv1alpha1.NodeAdmission{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, admission); apierrors.IsNotFound(err) {
		return namespace, nil, "", nil
	} else if err != nil {
		return "", nil, "", fmt.Errorf("read NodeAdmission %s: %w", status.NodeName, err)
	}
	return namespace, admission, admission.Annotations[EntryHostKeyAnnotation], nil
}

// numberTaken says why a machine cannot have the number it was admitted with:
// it is another node already (name), or another machine's node has it.
func numberTaken(class *stationv1alpha1.NodeClass, admissions []stationv1alpha1.NodeAdmission, name string, number int) string {
	asked := fmt.Sprintf(class.Spec.Naming.NodeName, number)
	switch {
	case name != "" && name != asked:
		return fmt.Sprintf("the machine is %s already and keeps its number, not %d", name, number)
	case name == "" && slices.ContainsFunc(admissions, func(admission stationv1alpha1.NodeAdmission) bool { return admission.Name == asked }):
		return fmt.Sprintf("number %d is taken: %s is another machine; admit it again with another number", number, asked)
	}
	return ""
}

// newAdmission is the NodeAdmission that gives a machine the node name candidate.
func (r *MachineReconciler) newAdmission(machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace, candidate string, number int, suffix string) *stationv1alpha1.NodeAdmission {
	admit := machine.Spec.Admit
	_, model := effectiveNodeClassIdentity(class)
	labels, own := admissionLabels(class, admit.Labels, number, suffix)
	// Nobody holds the code of this hash: the join gives the admission its code when it runs the installer.
	digest := sha256.Sum256([]byte(rand.Text()))
	return &stationv1alpha1.NodeAdmission{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: candidate, Annotations: map[string]string{machineLabelsAnnotation: strings.Join(own, ",")}},
		Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: admit.ClusterID, Site: machine.Spec.Site, CodeHash: hex.EncodeToString(digest[:]), ExpiresAt: metav1.NewTime(r.Now()),
			Labels: labels, Taints: class.Spec.Taints, NodeClass: class.Name, Serial: machine.Status.Serial, IssuedBy: admit.RequestedBy,
			Machine: &stationv1alpha1.NodeMachine{Category: stationv1alpha1.MachineCategoryRobot, Model: model, Body: admit.Labels["rlark.io/robot-body"]}},
	}
}

// admissionLabels are a new node's labels: its class's, those it was admitted
// with, and its class's numbered ones; own lists those its machine has values
// of its own for.
func admissionLabels(class *stationv1alpha1.NodeClass, admitted map[string]string, number int, suffix string) (map[string]string, []string) {
	labels, own := map[string]string{}, slices.Collect(maps.Keys(admitted))
	maps.Copy(labels, class.Spec.Labels)
	maps.Copy(labels, admitted)
	for key, value := range class.Spec.Naming.Labels {
		labels[key] = fmt.Sprintf(value, number) + suffix
		own = append(own, key)
	}
	slices.Sort(own)
	return labels, own
}
