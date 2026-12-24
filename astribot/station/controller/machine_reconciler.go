package controller

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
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

func machineClassName(machine *stationv1alpha1.Machine) string {
	if machine.Spec.Admit != nil && machine.Spec.Admit.NodeClass != "" {
		return machine.Spec.Admit.NodeClass
	}
	return machine.Spec.NodeClass
}

// machineIsNode says whether the machine is, or is becoming, a cluster's node of that name.
func machineIsNode(machine *stationv1alpha1.Machine, clusterID, nodeName string) bool {
	return machine.Status.ClusterID == clusterID && machine.Status.NodeName == nodeName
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
		patch := client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
		if patchErr := r.Client.Status().Patch(ctx, machine, patch); patchErr != nil && !apierrors.IsNotFound(patchErr) {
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
	status, admit := &machine.Status, machine.Spec.Admit
	if err := r.observeMachineIdentity(ctx, machine); err != nil {
		return reconcile.Result{}, err
	}
	admittedAsServer := admit != nil && admit.Type == stationv1alpha1.MachineCategoryServer
	if admittedAsServer || status.NodeJoin != nil {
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
	class, refusal, err := r.class(ctx, machine, className)
	if err != nil {
		return reconcile.Result{}, err
	}
	if refusal != nil {
		status.Problem, status.Message = refusal.problem, refusal.message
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
func (r *MachineReconciler) reconcileSeen(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, node machineNode,
) (reconcile.Result, error) {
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
		status.Problem = stationv1alpha1.MachineHostKeyChanged
		status.Message = "the machine no longer shows the key it was admitted with; admit it again if it is the same machine"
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
	if !refused || !unrecognised || status.InspectedAt == nil {
		return false
	}
	admittedAnew := status.InspectedAt.Before(&admit.RequestedAt)
	return !admittedAnew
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
func (r *MachineReconciler) joined(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, node machineNode, showsFactoryKey bool,
) (done bool, err error) {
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

// machineRefusal is why a Machine cannot be admitted, as its status says it.
type machineRefusal struct{ problem, message string }

// class reads a Machine's class, or why the Machine cannot be admitted with it.
func (r *MachineReconciler) class(ctx context.Context, machine *stationv1alpha1.Machine, name string) (*stationv1alpha1.NodeClass, *machineRefusal, error) {
	class := &stationv1alpha1.NodeClass{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Name: name}, class); apierrors.IsNotFound(err) {
		return nil, &machineRefusal{stationv1alpha1.MachineClassIncomplete, "NodeClass " + name + " does not exist"}, nil
	} else if err != nil {
		return nil, nil, fmt.Errorf("read NodeClass %s: %w", name, err)
	}
	if registered, err := robotModelRegistered(ctx, r.Reader, class.Spec.Model); err != nil {
		return nil, nil, fmt.Errorf("validate RobotModel for NodeClass %s: %w", name, err)
	} else if !registered {
		return nil, &machineRefusal{stationv1alpha1.MachineUnknownModel, name + " refers to an unregistered RobotModel"}, nil
	}
	if refusal := classRefusal(machine.Spec.Admit, class); refusal != nil {
		return nil, refusal, nil
	}
	return class, nil, nil
}

// classRefusal is why a class admits no Machine, or not the one admitted so; nil when it does.
func classRefusal(admit *stationv1alpha1.MachineAdmit, class *stationv1alpha1.NodeClass) *machineRefusal {
	kind, model := effectiveNodeClassIdentity(class)
	if kind == string(stationv1alpha1.MachineCategoryServer) {
		return &machineRefusal{stationv1alpha1.MachineClassIncomplete, "Server classes are not joined through Machine admission"}
	}
	if admit != nil {
		if admit.Type == stationv1alpha1.MachineCategoryRobot && kind != string(stationv1alpha1.MachineCategoryRobot) {
			return &machineRefusal{stationv1alpha1.MachineClassIncomplete, "the selected NodeClass is not a Robot class"}
		}
		if admit.Model != "" && model != "" && admit.Model != model {
			return &machineRefusal{stationv1alpha1.MachineUnknownModel, "the selected model does not match the NodeClass model"}
		}
	}
	if class.Spec.Access == nil || class.Spec.Discovery == nil {
		return &machineRefusal{stationv1alpha1.MachineClassIncomplete, "NodeClass " + class.Name + " declares no access or no discovery"}
	}
	return nil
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
	admission, err := readAdmission(ctx, r.Reader, namespace, status.NodeName)
	if apierrors.IsNotFound(err) {
		return machineNode{namespace: namespace}, nil
	} else if err != nil {
		return machineNode{}, err
	}
	return machineNode{namespace: namespace, admission: admission, ownKey: admission.Annotations[EntryHostKeyAnnotation]}, nil
}
