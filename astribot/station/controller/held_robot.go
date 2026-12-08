package controller

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	// RobotHolderLabel is who drives a robot: "vendor" (its own software; RLark runs nothing on it) or "rlark".
	RobotHolderLabel = "rlark.io/robot-holder"
	RobotHeldVendor  = "vendor"
	RobotHeldRLark   = "rlark"

	nodeCategoryKey = "rlark.io/node-category"

	// The RLark agent's own lease of a node's heartbeat, which the management plane judges a node by.
	nodeHeartbeatLeasePrefix = "node-heartbeat-"
	heldLeaseSeconds         = 90
	heldPeriod               = 30 * time.Second
)

// HeldRobotReconciler keeps the management Node of a robot that has joined
// and is held by its vendor: the robot has its tunnel and no kubelet (the
// vendor's teleoperation shields all its CPUs, which leaves a kubelet none),
// so no agent on it reports. This reports for it, to the same records: the
// management Node, which has the labels its admission gives it and takes no
// work; its heartbeat; and the node's NetworkEnrollment, which the pages and
// APIs of site nodes, links and admissions read. It is seen while it answers
// through its tunnel. When RLark takes it over, its own agent's reports pass
// the record to its Kubernetes Node as they do for any machine that joins anew.
type HeldRobotReconciler struct {
	Client client.Client
	Reader client.Reader
	// Machines is the namespace of the Machines, whose return a robot answering again finishes.
	Machines string
	// Answers says whether the robot answers at its tunnel address.
	Answers func(ctx context.Context, address string) bool
	Now     func() time.Time
	// Digest is the sha256 of this program: it is the agent that reports.
	Digest string
}

// AnswersSSH says whether a machine takes a connection on its SSH port.
func AnswersSSH(ctx context.Context, address string) bool {
	dialer := net.Dialer{Timeout: 3 * time.Second}
	connection, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address, "22"))
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}

func (r *HeldRobotReconciler) SetupWithManager(mgr manager.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).Named("held-robot").
		For(&stationv1alpha1.NodeAdmission{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: 128}).
		Complete(r)
}

func (r *HeldRobotReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := r.Reader.Get(ctx, req.NamespacedName, admission); apierrors.IsNotFound(err) {
		return reconcile.Result{}, nil
	} else if err != nil {
		return reconcile.Result{}, fmt.Errorf("read NodeAdmission: %w", err)
	}
	// Redeemed: the machine has its tunnel. Joined: its record says so too.
	if admission.Spec.Labels[RobotHolderLabel] != RobotHeldVendor || admission.Spec.PublicKey == "" || admission.Status.Address == "" ||
		admission.Status.Phase != stationv1alpha1.NodeAdmissionRedeemed && admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined {
		return reconcile.Result{}, nil
	}
	namespace, address := admission.Spec.ClusterID, admission.Status.Address
	// Returned while it did not answer: once it does, its Machine is no longer offline, and its handover is done.
	if admission.Annotations[HandoverOwedAnnotation] != "" && r.Answers(ctx, address) {
		if err := r.handOver(ctx, admission); err != nil {
			return reconcile.Result{}, err
		}
	}
	node := &unstructured.Unstructured{}
	node.SetGroupVersionKind(rlarkNodeGVK)
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: admission.Name}, node); apierrors.IsNotFound(err) {
		node.SetNamespace(namespace)
		node.SetName(admission.Name)
		node.SetLabels(maps.Clone(admission.Spec.Labels))
		if err := unstructured.SetNestedField(node.Object, true, "spec", "unschedulable"); err != nil {
			return reconcile.Result{}, err
		}
		if err := r.Client.Create(ctx, node); err != nil {
			return reconcile.Result{}, fmt.Errorf("create the management Node of held robot %s: %w", admission.Name, err)
		}
	} else if err != nil {
		return reconcile.Result{}, fmt.Errorf("read the management Node of held robot %s: %w", admission.Name, err)
	}
	// A Node an agent has reported is the agent's.
	if uid, _, _ := unstructured.NestedString(node.Object, "status", "kubernetesNodeUID"); uid != "" {
		return reconcile.Result{RequeueAfter: heldPeriod}, nil
	}
	// The console groups nodes by the management plane's annotation.
	if category := admission.Spec.Labels[nodeCategoryKey]; category != "" && node.GetAnnotations()[nodeCategoryKey] != category {
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]any{nodeCategoryKey: category}}})
		if err := r.Client.Patch(ctx, node, client.RawPatch(types.MergePatchType, patch)); err != nil {
			return reconcile.Result{}, fmt.Errorf("write the category of held robot %s: %w", admission.Name, err)
		}
	}
	wanted := []any{map[string]any{"type": "InternalIP", "address": address}}
	if addresses, _, _ := unstructured.NestedSlice(node.Object, "status", "addresses"); len(addresses) != 1 || addresses[0].(map[string]any)["address"] != address {
		patch, _ := json.Marshal(map[string]any{"status": map[string]any{"addresses": wanted}})
		if err := r.Client.Status().Patch(ctx, node, client.RawPatch(types.MergePatchType, patch)); err != nil {
			return reconcile.Result{}, fmt.Errorf("write the address of held robot %s: %w", admission.Name, err)
		}
	}
	if r.Answers(ctx, address) {
		if err := r.beat(ctx, namespace, admission.Name); err != nil {
			return reconcile.Result{}, err
		}
		if err := r.report(ctx, admission, string(node.GetUID())); err != nil {
			return reconcile.Result{}, err
		}
	}
	return reconcile.Result{RequeueAfter: heldPeriod}, nil
}

// handOver takes back the offline of the robot's Machine, whose reconciler then returns the robot with it.
func (r *HeldRobotReconciler) handOver(ctx context.Context, admission *stationv1alpha1.NodeAdmission) error {
	machines := &stationv1alpha1.MachineList{}
	if err := r.Reader.List(ctx, machines, client.InNamespace(r.Machines)); err != nil {
		return fmt.Errorf("list Machines: %w", err)
	}
	for i := range machines.Items {
		machine := &machines.Items[i]
		if machine.Status.NodeName != admission.Name || machine.Status.ClusterID != admission.Spec.ClusterID ||
			machine.Spec.Admit == nil || !machine.Spec.Admit.Offline {
			continue
		}
		patch := []byte(`{"spec":{"admit":{"offline":false}}}`)
		if err := r.Client.Patch(ctx, machine, client.RawPatch(types.MergePatchType, patch)); err != nil {
			return fmt.Errorf("finish the return of %s: %w", admission.Name, err)
		}
	}
	return nil
}

// report writes the node's record as station-api writes one an agent reports.
// The Node it is of is the management Node: there is no other.
func (r *HeldRobotReconciler) report(ctx context.Context, admission *stationv1alpha1.NodeAdmission, nodeUID string) error {
	enrollment := &stationv1alpha1.NetworkEnrollment{}
	if err := r.Reader.Get(ctx, client.ObjectKeyFromObject(admission), enrollment); apierrors.IsNotFound(err) {
		enrollment = &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Namespace: admission.Namespace, Name: admission.Name, Labels: map[string]string{RobotHolderLabel: RobotHeldVendor}},
			Spec: stationv1alpha1.NetworkEnrollmentSpec{ClusterID: admission.Spec.ClusterID, NodeUID: nodeUID, PublicKey: admission.Spec.PublicKey}}
		if err := r.Client.Create(ctx, enrollment); err != nil {
			return fmt.Errorf("create the record of held robot %s: %w", admission.Name, err)
		}
	} else if err != nil {
		return fmt.Errorf("read the record of held robot %s: %w", admission.Name, err)
	} else if enrollment.Spec.PublicKey != admission.Spec.PublicKey || enrollment.Labels[RobotHolderLabel] != RobotHeldVendor || enrollment.Spec.NodeUID != nodeUID {
		base := enrollment.DeepCopy()
		enrollment.Spec.PublicKey, enrollment.Spec.NodeUID = admission.Spec.PublicKey, nodeUID
		if enrollment.Labels == nil {
			enrollment.Labels = map[string]string{}
		}
		enrollment.Labels[RobotHolderLabel] = RobotHeldVendor
		if err := r.Client.Patch(ctx, enrollment, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("write the key and holder of held robot %s: %w", admission.Name, err)
		}
	}
	// The interface is its configuration's, which only the network's answer has.
	var config struct {
		Interface string `json:"interface"`
	}
	_ = json.Unmarshal([]byte(cmp.Or(enrollment.Status.Config, admission.Status.Config)), &config)
	now := metav1.NewTime(r.Now())
	observation := &stationv1alpha1.NodeObservation{ReportedAt: now, NodeUID: nodeUID, Agent: stationv1alpha1.AgentProgram{Digest: r.Digest}}
	if machine := admission.Spec.Machine; machine != nil {
		observation.Identity = &stationv1alpha1.NodeIdentityObservation{Category: string(machine.Category), Model: machine.Model, Source: "node-labels", ReportedAt: now}
	}
	if config.Interface != "" {
		observation.Wireguard = &stationv1alpha1.WireguardObservation{Interface: config.Interface, PublicKey: admission.Spec.PublicKey, Addresses: []string{admission.Status.Address + "/32"}}
	}
	base := enrollment.DeepCopy()
	enrollment.Status.Observation = observation
	if err := r.Client.Status().Patch(ctx, enrollment, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("report held robot %s: %w", admission.Name, err)
	}
	return nil
}

func (r *HeldRobotReconciler) beat(ctx context.Context, namespace, name string) error {
	seconds, now, holder := int32(heldLeaseSeconds), metav1.NewMicroTime(r.Now()), "station-controller"
	spec := coordinationv1.LeaseSpec{HolderIdentity: &holder, LeaseDurationSeconds: &seconds, RenewTime: &now}
	lease := &coordinationv1.Lease{}
	key := types.NamespacedName{Namespace: namespace, Name: nodeHeartbeatLeasePrefix + name}
	err := r.Reader.Get(ctx, key, lease)
	if apierrors.IsNotFound(err) {
		lease = &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}, Spec: spec}
		err = r.Client.Create(ctx, lease)
	} else if err == nil {
		lease.Spec = spec
		err = r.Client.Update(ctx, lease)
	}
	if err != nil {
		return fmt.Errorf("renew the heartbeat of held robot %s: %w", name, err)
	}
	return nil
}
