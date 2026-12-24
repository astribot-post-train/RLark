package controller

import (
	"context"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func (r *MachineReconciler) SetupWithManager(mgr manager.Manager) error {
	ofMachine := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
		if name := object.GetLabels()[stationv1alpha1.MachineLabel]; name != "" {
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

func (r *MachineReconciler) ofAdmission(ctx context.Context, object client.Object) []reconcile.Request {
	admission := object.(*stationv1alpha1.NodeAdmission)
	return r.machinesWhere(ctx, func(machine *stationv1alpha1.Machine) bool {
		sameSerial := admission.Spec.Serial != "" && machine.Status.Serial == admission.Spec.Serial
		return sameSerial || machineIsNode(machine, admission.Spec.ClusterID, admission.Name)
	})
}

func (r *MachineReconciler) ofEnrollment(ctx context.Context, object client.Object) []reconcile.Request {
	enrollment := object.(*stationv1alpha1.NetworkEnrollment)
	return r.machinesWhere(ctx, func(machine *stationv1alpha1.Machine) bool {
		return machineIsNode(machine, enrollment.Spec.ClusterID, enrollment.Name)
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
