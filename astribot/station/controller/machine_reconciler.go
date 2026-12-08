package controller

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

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
	// MachineLabel is on the NodeOperation that joins a Machine and names it.
	MachineLabel = "station.rlark.io/machine"
	// machineRequestAnnotation is, on that NodeOperation, the generation of
	// the Machine it was made for: a request made anew gets a new operation.
	machineRequestAnnotation = "station.rlark.io/machine-generation"
	// machineLabelsAnnotation lists, on a NodeAdmission, the labels its
	// machine has values of its own for; the class does not put them back.
	machineLabelsAnnotation = "station.rlark.io/machine-labels"
	// MachineNodeJoinLabel is written by the Gateway on a Server NodeJoin.
	MachineNodeJoinLabel = "station.rlark.io/machine"
	// A machine is on the network now if it was seen this recently.
	machinePresent = 5 * time.Minute
	// A machine that waits to be admitted is looked at again this often.
	machineInspectEvery = 5 * time.Minute
	machineCandidateTTL = 7 * 24 * time.Hour
)

// bodySerialPattern is an SN that ends in the three digits that number a machine.
var bodySerialPattern = regexp.MustCompile(`^[A-Za-z0-9-]{0,61}[0-9]{3}$`)

// MachineInspection is what a login says a machine is.
type MachineInspection struct {
	// Serial is read on the entry device.
	Serial string
	// BodySerial is the SN of its body, empty where its class names none or
	// the file does not hold one.
	BodySerial string
	// NodeHostKey is the key the computer behind it showed; NodeName the
	// name it is a node under, empty if it is none.
	NodeHostKey, NodeName string
}

// MachineInspector logs in to a machine and reads what it is. The serial is
// returned even when the computer behind the entry device does not answer.
type MachineInspector interface {
	Inspect(ctx context.Context, class string, at MachineAddress) (MachineInspection, error)
}

// SSHMachineInspector inspects with the accounts of the machine's class.
type SSHMachineInspector struct{ Access NodeClassAccess }

func (i SSHMachineInspector) Inspect(ctx context.Context, name string, at MachineAddress) (MachineInspection, error) {
	class, accounts, err := i.Access.class(ctx, name)
	if err != nil {
		return MachineInspection{}, err
	}
	defer accounts.clear()
	entry, _, err := dialEntry(ctx, class, accounts, at)
	if err != nil {
		return MachineInspection{}, err
	}
	serial, err := RunNodeSSHStream(ctx, entry, "tr -d '\\000' < "+shellQuote(class.Spec.Access.Entry.SerialFile), nil)
	_ = entry.Close()
	if err != nil {
		return MachineInspection{}, fmt.Errorf("read the machine's serial on its entry device: %w", err)
	}
	seen := MachineInspection{Serial: strings.TrimSpace(string(serial))}
	if seen.Serial == "" {
		return seen, errors.New("the entry device's serial file is empty")
	}
	node, sudo, hostKey, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return seen, err
	}
	defer node.Close()
	output, err := RunNodeSudoScript(ctx, node, installObservationScript, sudo)
	if err != nil {
		return seen, fmt.Errorf("read whether the machine is a node: %w", err)
	}
	seen.NodeHostKey, seen.NodeName = hostKey, parseInstallObservation(output).Node
	if naming := class.Spec.Naming; naming != nil && naming.BodySerial != nil {
		line, err := RunNodeSSHStream(ctx, node, "sed -n "+shellQuote("s/^"+naming.BodySerial.Key+": *//p")+" "+shellQuote(naming.BodySerial.File)+" || true", nil)
		if err != nil {
			return seen, fmt.Errorf("read the SN of the machine's body: %w", err)
		}
		if serial := strings.TrimSpace(string(line)); bodySerialPattern.MatchString(serial) {
			seen.BodySerial = serial
		}
	}
	return seen, nil
}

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

func (r *MachineReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *MachineReconciler) SetupWithManager(mgr manager.Manager) error {
	if err := registerMachineNodeJoinKinds(mgr.GetScheme()); err != nil {
		return fmt.Errorf("register NodeJoin observation kind: %w", err)
	}
	ofMachine := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
		if name := object.GetLabels()[MachineNodeJoinLabel]; name != "" {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: r.Namespace, Name: name}}}
		}
		if name := object.GetLabels()[MachineLabel]; name != "" {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: r.Namespace, Name: name}}}
		}
		return nil
	})
	return ctrl.NewControllerManagedBy(mgr).Named("machine").
		For(&stationv1alpha1.Machine{}).
		Watches(&stationv1alpha1.NodeOperation{}, ofMachine).
		Watches(&machineNodeJoinResource{TypeMeta: metav1.TypeMeta{APIVersion: machineNodeJoinGV, Kind: "NodeJoin"}}, ofMachine).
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
		if !machine.CreationTimestamp.IsZero() && !r.now().Before(expires) {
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

func candidateRequeue(machine *stationv1alpha1.Machine, now time.Time) time.Duration {
	base := machine.CreationTimestamp.Time
	if machine.Status.Entry.LastSeen != nil {
		base = machine.Status.Entry.LastSeen.Time
	}
	if base.IsZero() {
		return machineCandidateTTL
	}
	remaining := base.Add(machineCandidateTTL).Sub(now)
	if remaining < time.Minute {
		return time.Minute
	}
	return remaining
}

func (r *MachineReconciler) reconcile(ctx context.Context, machine *stationv1alpha1.Machine) (reconcile.Result, error) {
	status := &machine.Status
	if err := r.observeMachineIdentity(ctx, machine); err != nil {
		return reconcile.Result{}, err
	}
	if machine.Spec.Admit != nil && machine.Spec.Admit.Type == stationv1alpha1.MachineTypeServer || status.NodeJoin != nil {
		_, err := r.projectNodeJoin(ctx, machine)
		return reconcile.Result{RequeueAfter: machineInspectEvery}, err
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
	class := &stationv1alpha1.NodeClass{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Name: className}, class); err != nil {
		if apierrors.IsNotFound(err) {
			status.Problem, status.Message = stationv1alpha1.MachineClassIncomplete, "NodeClass "+className+" does not exist"
			return reconcile.Result{}, nil
		}
		return reconcile.Result{}, fmt.Errorf("read NodeClass %s: %w", className, err)
	}
	if err := validateNodeClassModel(ctx, r.Reader, class); err != nil {
		if errors.Is(err, errRobotModelNotFound) {
			status.Problem, status.Message = stationv1alpha1.MachineUnknownModel, className+" refers to an unregistered RobotModel"
			return reconcile.Result{}, nil
		}
		return reconcile.Result{}, fmt.Errorf("validate RobotModel for NodeClass %s: %w", className, err)
	}
	classKind, _ := effectiveNodeClassIdentity(class)
	if classKind == string(stationv1alpha1.NodeClassKindServer) {
		status.Problem, status.Message = stationv1alpha1.MachineClassIncomplete, "Server classes are not joined through Machine admission"
		return reconcile.Result{}, nil
	}
	if machine.Spec.Admit != nil {
		if machine.Spec.Admit.Type == stationv1alpha1.MachineTypeRobot && classKind != string(stationv1alpha1.NodeClassKindRobot) {
			status.Problem, status.Message = stationv1alpha1.MachineClassIncomplete, "the selected NodeClass is not a Robot class"
			return reconcile.Result{}, nil
		}
		classModel := effectiveModel(class)
		if machine.Spec.Admit.Model != "" && classModel != "" && machine.Spec.Admit.Model != classModel {
			status.Problem, status.Message = stationv1alpha1.MachineUnknownModel, "the selected model does not match the NodeClass model"
			return reconcile.Result{}, nil
		}
	}
	if class.Spec.Access == nil || class.Spec.Discovery == nil {
		status.Problem, status.Message = stationv1alpha1.MachineClassIncomplete, "NodeClass "+class.Name+" declares no access or no discovery"
		return reconcile.Result{}, nil
	}
	// The key its entry device was given when it joined, as its NodeAdmission records it.
	ownKey := ""
	if status.NodeName != "" {
		namespace, err := r.Clusters.Namespace(ctx, status.ClusterID)
		if err != nil {
			return reconcile.Result{}, fmt.Errorf("resolve cluster %s: %w", status.ClusterID, err)
		}
		admission := &stationv1alpha1.NodeAdmission{}
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, admission); err != nil && !apierrors.IsNotFound(err) {
			return reconcile.Result{}, fmt.Errorf("read NodeAdmission %s: %w", status.NodeName, err)
		}
		if !apierrors.IsNotFound(err) {
			ownKey = admission.Annotations[EntryHostKeyAnnotation]
		}
	}
	if requestID := machine.Spec.RejoinRequestID; requestID != "" && requestID != status.RejoinRequestID {
		retryStoppedRejoin := false
		if status.Phase == stationv1alpha1.MachineAdmitted && status.RejoinRequestID != "" && status.Operation != "" {
			previousNamespace, err := r.Clusters.Namespace(ctx, status.ClusterID)
			if err != nil {
				return reconcile.Result{}, fmt.Errorf("resolve cluster %s: %w", status.ClusterID, err)
			}
			previous := &stationv1alpha1.NodeOperation{}
			if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: previousNamespace, Name: status.Operation}, previous); err != nil {
				return reconcile.Result{}, fmt.Errorf("read previous rejoin operation %s: %w", status.Operation, err)
			}
			retryStoppedRejoin = previous.Status.Phase == "Failed" || previous.Status.Phase == "Blocked"
		}
		if (status.Phase != stationv1alpha1.MachineJoined && !retryStoppedRejoin) || status.NodeName == "" || status.ClusterID == "" {
			status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, "machine is not an existing joined node"
			return reconcile.Result{}, nil
		}
		namespace, err := r.Clusters.Namespace(ctx, status.ClusterID)
		if err != nil {
			return reconcile.Result{}, fmt.Errorf("resolve cluster %s: %w", status.ClusterID, err)
		}
		admission := &stationv1alpha1.NodeAdmission{}
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, admission); err != nil {
			if apierrors.IsNotFound(err) {
				status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, "the existing NodeAdmission is missing"
				return reconcile.Result{}, nil
			}
			return reconcile.Result{}, fmt.Errorf("read NodeAdmission %s: %w", status.NodeName, err)
		}
		if admission.Spec.ClusterID != status.ClusterID || admission.Spec.Serial == "" || admission.Spec.Serial != status.Serial || admission.Spec.NodeClass != class.Name || admission.Spec.Machine == nil || admission.Spec.Machine.Category != stationv1alpha1.MachineCategoryRobot {
			status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, "the existing NodeAdmission identity does not match this Robot Machine"
			return reconcile.Result{}, nil
		}
		// The rejoin is of the Node instance the robot's record names: the install check refuses a member Node of
		// another UID, so an operation without it could never pass (12-07: s1u-291 stuck at "UID does not match").
		enrollment := &stationv1alpha1.NetworkEnrollment{}
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, enrollment); err != nil && !apierrors.IsNotFound(err) {
			return reconcile.Result{}, fmt.Errorf("read NetworkEnrollment %s: %w", status.NodeName, err)
		}
		if enrollment.Spec.NodeUID == "" {
			status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, "the existing node's record names no Node UID"
			return reconcile.Result{}, nil
		}
		requestedBy := machine.Spec.RejoinRequestedBy
		if requestedBy == "" {
			requestedBy = "station-controller"
		}
		digest := sha256.Sum256([]byte(status.NodeName + "\x00" + requestID))
		operationID := "rejoin-" + hex.EncodeToString(digest[:8])
		status.Entry.HostKeyFingerprint = entryLoginKey(machine, ownKey)
		if err := r.startJoinRequest(ctx, machine, class, namespace, requestedBy, "rejoin-"+requestID, operationID, enrollment.Spec.NodeUID); err != nil {
			return reconcile.Result{}, err
		}
		status.RejoinRequestID = requestID
		return reconcile.Result{}, nil
	}
	// Station API creates a Machine and then says where it saw it.
	if status.Entry.Address == "" {
		return reconcile.Result{}, nil
	}
	// A machine whose entry device was given keys of its own when it joined is
	// known by the key its NodeAdmission records, whatever key was last
	// written of it; one turned away for showing a key is looked at by that
	// one again. A joined machine written with its class's factory key is
	// looked at by that key: set up anew, it shows it.
	factory := class.Spec.Discovery.HostKeyFingerprints
	if ownKey != "" && ownKey != status.Entry.HostKeyFingerprint &&
		(status.Phase == stationv1alpha1.MachineJoined && !slices.Contains(factory, status.Entry.HostKeyFingerprint) || status.Problem == stationv1alpha1.MachineHostKeyChanged) {
		status.Entry.HostKeyFingerprint, status.InspectedAt = ownKey, nil
	}
	factoryKey := slices.Contains(factory, status.Entry.HostKeyFingerprint)
	showsLoginKey := status.Entry.HostKeyFingerprint == entryLoginKey(machine, ownKey)
	switch status.Phase {
	case stationv1alpha1.MachineAdmitted:
		return r.follow(ctx, machine, class, ownKey)
	case stationv1alpha1.MachineJoined:
		if admit := machine.Spec.Admit; admit != nil && admit.Holder != "" && status.Operation != "" {
			done, result, err := r.held(ctx, machine, class)
			if done || err != nil {
				return result, err
			}
		}
		removed, err := r.nodeRemoved(ctx, status.ClusterID, status.NodeName)
		if err != nil {
			return reconcile.Result{}, err
		}
		if removed {
			// Its node was removed: the machine is looked at anew, and can be admitted again.
			status.Phase, status.ClusterID, status.NodeName, status.Operation, status.InspectedAt = stationv1alpha1.MachineDiscovered, "", "", "", nil
			break
		}
		if !factoryKey || !showsLoginKey {
			return reconcile.Result{}, nil
		}
		// A joined machine that shows the factory's key again was set up anew.
		status.InspectedAt = nil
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

	// A machine with a problem is looked at again when it is asked for anew, not at every sighting; one
	// that waits for another machine with its serial to go, for its class's passwords, or for a fault
	// that is not its own to pass, at every sighting.
	if status.InspectedAt == nil || r.now().Sub(status.InspectedAt.Time) >= machineInspectEvery ||
		slices.Contains([]string{stationv1alpha1.MachineDuplicateSerial, stationv1alpha1.MachineAccessUnconfigured, stationv1alpha1.MachineHubUnreachable, stationv1alpha1.MachineInspectFailed}, status.Problem) ||
		machine.Spec.Admit != nil && status.Problem != "" && status.InspectedAt.Before(&machine.Spec.Admit.RequestedAt) {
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
				return reconcile.Result{}, fmt.Errorf("inspect Machine %s: %w", machine.Name, err)
			}
			// A machine of a node that shows the key its admission records, or
			// its class's factory key (set up anew), is that machine: it is
			// known by the key it shows and looked at again.
			var mismatch *SSHHostKeyMismatchError
			if problem == stationv1alpha1.MachineHostKeyChanged && status.NodeName != "" && errors.As(err, &mismatch) && (mismatch.Received == ownKey || slices.Contains(factory, mismatch.Received)) {
				status.Entry.HostKeyFingerprint, status.InspectedAt, status.Problem, status.Message = mismatch.Received, nil, "", ""
				return reconcile.Result{Requeue: true}, nil
			}
			now := metav1.NewTime(r.now())
			status.Phase, status.Problem, status.Message, status.InspectedAt = stationv1alpha1.MachineDiscovered, problem, message, &now
			return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
		}
		now := metav1.NewTime(r.now())
		status.InspectedAt = &now
		status.NodeHostKeyFingerprint, status.BodySerial, status.Problem, status.Message = seen.NodeHostKey, seen.BodySerial, "", ""
		if done, result, err := r.settle(ctx, machine, class, seen, factoryKey); done {
			return result, err
		}
	}
	if status.Problem != "" || machine.Spec.Admit == nil {
		return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
	}
	return r.admit(ctx, machine, class)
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
		recentInterval := status.Entry.DiscoveryScanID == "" && other.Status.Entry.LastSeen != nil && r.now().Sub(other.Status.Entry.LastSeen.Time) < machinePresent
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
	if given {
		asked := fmt.Sprintf(class.Spec.Naming.NodeName, number)
		problem := ""
		if name != "" && name != asked {
			problem = fmt.Sprintf("the machine is %s already and keeps its number, not %d", name, number)
		} else if name == "" && slices.ContainsFunc(admissions.Items, func(admission stationv1alpha1.NodeAdmission) bool { return admission.Name == asked }) {
			problem = fmt.Sprintf("number %d is taken: %s is another machine; admit it again with another number", number, asked)
		}
		if problem != "" {
			status.Problem, status.Message = stationv1alpha1.MachineNumberTaken, problem
			return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
		}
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
		labels, own := map[string]string{}, []string{}
		for key, value := range class.Spec.Labels {
			labels[key] = value
			if replaced, ok := admit.Labels[key]; ok {
				labels[key] = replaced
				own = append(own, key)
			}
		}
		for key, value := range admit.Labels {
			if _, declared := class.Spec.Labels[key]; !declared {
				labels[key] = value
				own = append(own, key)
			}
		}
		for key, value := range class.Spec.Naming.Labels {
			labels[key] = fmt.Sprintf(value, taking) + suffix
			own = append(own, key)
		}
		slices.Sort(own)
		// Nobody holds the code of this hash: the join gives the admission its code when it runs the installer.
		unredeemable := make([]byte, 32)
		if _, err := rand.Read(unredeemable); err != nil {
			return reconcile.Result{}, err
		}
		digest := sha256.Sum256(unredeemable)
		admission := &stationv1alpha1.NodeAdmission{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: candidate, Annotations: map[string]string{machineLabelsAnnotation: strings.Join(own, ",")}},
			Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: admit.ClusterID, Site: machine.Spec.Site, CodeHash: hex.EncodeToString(digest[:]), ExpiresAt: metav1.NewTime(r.now()),
				Labels: labels, Taints: class.Spec.Taints, NodeClass: class.Name, Serial: status.Serial, IssuedBy: admit.RequestedBy,
				Machine: &stationv1alpha1.NodeMachine{Category: stationv1alpha1.MachineCategoryRobot, Model: effectiveModel(class), Body: admit.Labels["rlark.io/robot-body"]}},
		}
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

func (r *MachineReconciler) startJoin(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace, requestedBy string) error {
	generation := strconv.FormatInt(machine.Generation, 10)
	return r.startJoinRequest(ctx, machine, class, namespace, requestedBy, machine.Name+"-"+generation, generation, "")
}

func (r *MachineReconciler) startJoinRequest(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace, requestedBy, requestID, operationID, nodeUID string) error {
	status, access := &machine.Status, class.Spec.Access
	holder := ""
	if machine.Spec.Admit != nil && !strings.HasPrefix(operationID, "rejoin-") {
		holder = machine.Spec.Admit.Holder
	}
	// A robot RLark holds is returned to its vendor; another is joined for the one who is to hold it.
	action, kept, offline, name := "Join", "", false, types.NamespacedName{Namespace: namespace, Name: status.NodeName}
	if holder != "" {
		admission := &stationv1alpha1.NodeAdmission{}
		if err := r.Reader.Get(ctx, name, admission); err != nil {
			return fmt.Errorf("read NodeAdmission %s: %w", name.Name, err)
		}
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
	operationName := "join-" + status.NodeName + "-" + operationID
	operationGeneration := operationID
	if strings.HasPrefix(operationID, "rejoin-") {
		operationName = "join-" + operationID
		operationGeneration = strconv.FormatInt(machine.Generation, 10)
	}
	operation := &stationv1alpha1.NodeOperation{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: operationName,
			Labels: map[string]string{MachineLabel: machine.Name}, Annotations: map[string]string{machineRequestAnnotation: operationGeneration}},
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
	if err := r.Client.Create(ctx, operation); apierrors.IsAlreadyExists(err) {
		// This request joined the machine already, as a node removed since:
		// it is spent, and the machine waits to be admitted again.
		joined := &stationv1alpha1.NodeOperation{}
		if err := r.Reader.Get(ctx, client.ObjectKeyFromObject(operation), joined); err != nil {
			return fmt.Errorf("read the join of Machine %s: %w", machine.Name, err)
		}
		admission := &stationv1alpha1.NodeAdmission{}
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, admission); err != nil {
			return fmt.Errorf("read NodeAdmission %s: %w", status.NodeName, err)
		}
		if joined.Status.Phase == "Succeeded" && AdmissionNodeRemoved(admission) {
			status.Phase, status.ClusterID, status.NodeName, status.Operation = stationv1alpha1.MachineDiscovered, "", "", ""
			status.Problem, status.Message = "", "its node was removed; admit it again to join"
			return nil
		}
		if joined.Spec.RequestID != requestID || joined.CreationTimestamp.Before(&machine.CreationTimestamp) {
			// Another request's record under this name, or an earlier Machine's of the same name: the Machine was
			// made anew since (its generations begin again) and its earlier operations stayed. Following it would
			// take that request's end for this one's (12-03: the return of 313, 347, 147 and 352 never began). This
			// request gets a name of its own.
			operation.Name += "-" + strconv.FormatInt(time.Now().Unix(), 36)
			if err := r.Client.Create(ctx, operation); err != nil {
				return fmt.Errorf("start the join of Machine %s: %w", machine.Name, err)
			}
		}
	} else if err != nil {
		return fmt.Errorf("start the join of Machine %s: %w", machine.Name, err)
	}
	status.Phase, status.Operation, status.Problem, status.Message = stationv1alpha1.MachineAdmitted, operation.Name, "", ""
	return nil
}

// held answers for a joined robot that passes between its vendor and RLark.
// It keeps the key its entry device left the factory with, and held by its
// vendor it has no kubelet that says what node it is: it is not looked at
// anew. Asked since to change hands, it begins to.
func (r *MachineReconciler) held(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass) (bool, reconcile.Result, error) {
	status := &machine.Status
	namespace, err := r.Clusters.Namespace(ctx, status.ClusterID)
	if err != nil {
		return true, reconcile.Result{}, fmt.Errorf("resolve cluster %s: %w", status.ClusterID, err)
	}
	// An operation that is gone (its record cleaned up) says nothing of who holds the robot: its NodeAdmission does.
	operation := &stationv1alpha1.NodeOperation{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.Operation}, operation); err != nil && !apierrors.IsNotFound(err) {
		return true, reconcile.Result{}, fmt.Errorf("read NodeOperation %s: %w", status.Operation, err)
	}
	holder := operation.Spec.Holder
	if holder == "" {
		// Joined before robots could change hands: it is held as its NodeAdmission says (RLark's, a full node).
		admission := &stationv1alpha1.NodeAdmission{}
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, admission); err != nil {
			return true, reconcile.Result{}, fmt.Errorf("read NodeAdmission %s: %w", status.NodeName, err)
		}
		if holder = admission.Spec.Labels[RobotHolderLabel]; holder == "" {
			return false, reconcile.Result{}, nil
		}
	}
	removed, err := r.nodeRemoved(ctx, status.ClusterID, status.NodeName)
	if err != nil || removed {
		return false, reconcile.Result{}, err
	}
	if holder == machine.Spec.Admit.Holder && (holder != RobotHeldVendor || machine.Spec.Admit.Offline) {
		return true, reconcile.Result{}, nil
	}
	if holder == machine.Spec.Admit.Holder {
		// Returned without the robot, which answers again (HeldRobotReconciler took the Machine's offline back):
		// its owed handover is a return of its own.
		admission := &stationv1alpha1.NodeAdmission{}
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, admission); err != nil {
			return true, reconcile.Result{}, fmt.Errorf("read NodeAdmission %s: %w", status.NodeName, err)
		}
		if admission.Annotations[HandoverOwedAnnotation] == "" {
			return true, reconcile.Result{}, nil
		}
	}
	return true, reconcile.Result{}, r.startJoin(ctx, machine, class, namespace, machine.Spec.Admit.RequestedBy)
}

// setRobotHolder writes who holds a robot on its NodeAdmission, as one of the
// machine's own labels, and whether it has its node's components kept.
func setRobotHolder(ctx context.Context, reader client.Reader, writer client.Writer, name types.NamespacedName, holder string, kept bool) error {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := reader.Get(ctx, name, admission); err != nil {
		return fmt.Errorf("read NodeAdmission %s: %w", name.Name, err)
	}
	if admission.Spec.Labels[RobotHolderLabel] == holder && (holder == RobotHeldRLark || kept == (admission.Annotations[RobotKeptAnnotation] != "")) {
		return nil
	}
	if admission.Spec.Labels == nil {
		admission.Spec.Labels = map[string]string{}
	}
	if admission.Annotations == nil {
		admission.Annotations = map[string]string{}
	}
	admission.Spec.Labels[RobotHolderLabel] = holder
	// A takeover that stops on its way is asked for again with them: they go only when they are found gone.
	if kept {
		admission.Annotations[RobotKeptAnnotation] = "true"
	} else if holder == RobotHeldVendor {
		delete(admission.Annotations, RobotKeptAnnotation)
	}
	own := strings.FieldsFunc(admission.Annotations[machineLabelsAnnotation], func(r rune) bool { return r == ',' })
	if !slices.Contains(own, RobotHolderLabel) {
		own = append(own, RobotHolderLabel)
	}
	slices.Sort(own)
	admission.Annotations[machineLabelsAnnotation] = strings.Join(own, ",")
	if err := writer.Update(ctx, admission); err != nil {
		return fmt.Errorf("write the holder of %s: %w", name.Name, err)
	}
	return nil
}

// follow says on the Machine how its join goes.
func (r *MachineReconciler) follow(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, ownKey string) (reconcile.Result, error) {
	status := &machine.Status
	namespace, err := r.Clusters.Namespace(ctx, status.ClusterID)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("resolve cluster %s: %w", status.ClusterID, err)
	}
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
		admission := &stationv1alpha1.NodeAdmission{}
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, admission); err != nil {
			return reconcile.Result{}, fmt.Errorf("read NodeAdmission %s: %w", status.NodeName, err)
		}
		if key := admission.Annotations[EntryHostKeyAnnotation]; key != "" {
			status.Entry.HostKeyFingerprint = key
		}
		status.Phase, status.Problem, status.Message = stationv1alpha1.MachineJoined, "", ""
	case "Blocked", "Failed":
		// Asked for again since: the stopped join gives way to a new one.
		// A rejoin's operation is of the generation it was asked at too: a return asked after it stopped replaces it
		// (12-08: 291's rejoin, stopped at a robot that did not answer, kept its return from starting).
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

// nodeRemoved says whether the node a joined machine is was removed
// (StationTunnelRelease).
func (r *MachineReconciler) nodeRemoved(ctx context.Context, clusterID, nodeName string) (bool, error) {
	namespace, err := r.Clusters.Namespace(ctx, clusterID)
	if err != nil {
		return false, fmt.Errorf("resolve cluster %s: %w", clusterID, err)
	}
	admission := &stationv1alpha1.NodeAdmission{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: nodeName}, admission); apierrors.IsNotFound(err) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("read NodeAdmission %s: %w", nodeName, err)
	}
	return AdmissionNodeRemoved(admission), nil
}
