package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// admit gives the machine, once an administrator admitted it and nothing is in
// its way, its node name and starts its join. The name bound
// to the machine's serial is its name again; a new machine takes one by its number.
func (r *MachineReconciler) admit(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass,
) (reconcile.Result, error) {
	status, admit := &machine.Status, machine.Spec.Admit
	if status.Problem != "" || admit == nil {
		return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
	}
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
	name := "" // the one bound to its serial
	for i := range admissions.Items {
		if admissions.Items[i].Spec.Serial == status.Serial {
			name = admissions.Items[i].Name
		}
	}
	number, readable := numberOf(machine, class)
	if name == "" && !readable {
		status.Problem = stationv1alpha1.MachineBodySerialUnreadable
		status.Message = class.Spec.Naming.BodySerial.File + " holds no SN that ends in three digits; admit the machine again with a number"
		return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
	}
	if number.source == numberGiven {
		if problem := numberTaken(class, admissions.Items, name, number.value); problem != "" {
			status.Problem, status.Message = stationv1alpha1.MachineNumberTaken, problem
			return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
		}
	}
	if name == "" {
		if name, err = r.takeName(ctx, machine, class, namespace, admissions.Items, number); err != nil {
			return reconcile.Result{}, err
		}
	}
	status.ClusterID, status.NodeName = admit.ClusterID, name
	return reconcile.Result{}, r.startJoin(ctx, machine, class, namespace, admit.RequestedBy)
}

// numberSource is where the number of a new machine comes from.
type numberSource int

const (
	numberFree   numberSource = iota // the first one of its class no admission of the cluster has
	numberGiven                      // the administrator's, which it has or does not get
	numberOfBody                     // the last three digits of its body's SN
)

type machineNumber struct {
	value  int
	source numberSource
}

// numberOf is the number a new machine is to have; not readable when its class numbers by a body's SN that it lacks.
func numberOf(machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass) (number machineNumber, readable bool) {
	if given := machine.Spec.Admit.Number; given != nil {
		return machineNumber{int(*given), numberGiven}, true
	}
	if class.Spec.Naming.BodySerial == nil {
		return machineNumber{1, numberFree}, true
	}
	serial := machine.Status.BodySerial
	if serial == "" {
		return machineNumber{}, false
	}
	digits, _ := strconv.Atoi(serial[len(serial)-3:]) // bodySerialPattern
	return machineNumber{digits, numberOfBody}, true
}

// takeName creates the NodeAdmission of a new machine, which is what takes the number: of two machines that reach for
// the same one, one is told it exists and takes the next, or, numbered by its body's SN, the same number with -2, -3.
// A number an administrator gave is not exchanged for another.
func (r *MachineReconciler) takeName(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace string,
	admissions []stationv1alpha1.NodeAdmission, number machineNumber,
) (string, error) {
	for attempt := 0; ; attempt++ {
		value, suffix := number.value, ""
		if number.source != numberOfBody {
			value += attempt
		} else if attempt > 0 {
			suffix = fmt.Sprintf("-%d", attempt+1)
		}
		candidate := fmt.Sprintf(class.Spec.Naming.NodeName, value) + suffix
		if nameTaken(admissions, candidate) {
			continue
		}
		err := r.Client.Create(ctx, r.newAdmission(machine, class, namespace, candidate, value, suffix))
		if err == nil {
			return candidate, nil
		}
		if !apierrors.IsAlreadyExists(err) || number.source == numberGiven {
			return "", fmt.Errorf("admit Machine %s as %s: %w", machine.Name, candidate, err)
		}
	}
}

func nameTaken(admissions []stationv1alpha1.NodeAdmission, name string) bool {
	return slices.ContainsFunc(admissions, func(admission stationv1alpha1.NodeAdmission) bool { return admission.Name == name })
}

// numberTaken says why a machine cannot have the number it was admitted with:
// it is another node already (name), or another machine's node has it.
func numberTaken(class *stationv1alpha1.NodeClass, admissions []stationv1alpha1.NodeAdmission, name string, number int) string {
	asked := fmt.Sprintf(class.Spec.Naming.NodeName, number)
	switch {
	case name != "" && name != asked:
		return fmt.Sprintf("the machine is %s already and keeps its number, not %d", name, number)
	case name == "" && nameTaken(admissions, asked):
		return fmt.Sprintf("number %d is taken: %s is another machine; admit it again with another number", number, asked)
	}
	return ""
}

// newAdmission is the NodeAdmission that gives a machine the node name candidate.
func (r *MachineReconciler) newAdmission(
	machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, namespace, candidate string, number int, suffix string,
) *stationv1alpha1.NodeAdmission {
	admit := machine.Spec.Admit
	_, model := effectiveNodeClassIdentity(class)
	labels, own := admissionLabels(class, admit.Labels, number, suffix)
	// Nobody holds the code of this hash: the join gives the admission its code when it runs the installer.
	digest := sha256.Sum256([]byte(rand.Text()))
	return &stationv1alpha1.NodeAdmission{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: candidate,
			Annotations: map[string]string{stationv1alpha1.MachineOwnLabelsAnnotation: strings.Join(own, ",")},
		},
		Spec: stationv1alpha1.NodeAdmissionSpec{
			ClusterID: admit.ClusterID,
			Site:      machine.Spec.Site,
			CodeHash:  hex.EncodeToString(digest[:]),
			ExpiresAt: metav1.NewTime(r.Now()),
			Labels:    labels,
			Taints:    class.Spec.Taints,
			NodeClass: class.Name,
			Serial:    machine.Status.Serial,
			IssuedBy:  admit.RequestedBy,
			Machine: &stationv1alpha1.NodeMachine{
				Category: stationv1alpha1.MachineCategoryRobot, Model: model, Body: admit.Labels["rlark.io/robot-body"],
			},
		},
	}
}

// admissionLabels are a new node's labels: its class's, those it was admitted
// with, and its class's numbered ones; own lists those its machine has values
// of its own for.
func admissionLabels(
	class *stationv1alpha1.NodeClass, admitted map[string]string, number int, suffix string,
) (map[string]string, []string) {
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
