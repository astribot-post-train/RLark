package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
func (p machinePass) admit(ctx context.Context) (reconcile.Result, error) {
	status, admit := &p.machine.Status, p.machine.Spec.Admit
	if status.Problem != "" || admit == nil {
		return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
	}
	if p.class.Spec.Naming == nil {
		status.Problem, status.Message = stationv1alpha1.MachineClassIncomplete, "NodeClass "+p.class.Name+" declares no naming"
		return reconcile.Result{}, nil
	}
	namespace, err := p.Clusters.Namespace(ctx, admit.ClusterID)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("resolve cluster %s: %w", admit.ClusterID, err)
	}
	admissions := &stationv1alpha1.NodeAdmissionList{}
	if err := p.Reader.List(ctx, admissions, client.InNamespace(namespace)); err != nil {
		return reconcile.Result{}, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	name := "" // the one bound to its serial
	for i := range admissions.Items {
		if admissions.Items[i].Spec.Serial == status.Serial {
			name = admissions.Items[i].Name
		}
	}
	number, readable := numberOf(p.machine, p.class)
	if name == "" && !readable {
		status.Problem = stationv1alpha1.MachineBodySerialUnreadable
		status.Message = p.class.Spec.Naming.BodySerial.File + " holds no SN that ends in three digits; admit the machine again with a number"
		return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
	}
	if number.source == numberGiven {
		if problem := numberTaken(p.class, admissions.Items, name, number.value); problem != "" {
			status.Problem, status.Message = stationv1alpha1.MachineNumberTaken, problem
			return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
		}
	}
	if name == "" {
		if name, err = p.takeName(ctx, namespace, admissions.Items, number); err != nil {
			return reconcile.Result{}, err
		}
	}
	status.ClusterID, status.NodeName = admit.ClusterID, name
	return reconcile.Result{}, p.startJoin(ctx, namespace, admit.RequestedBy)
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
func (p machinePass) takeName(
	ctx context.Context, namespace string, admissions []stationv1alpha1.NodeAdmission, number machineNumber,
) (string, error) {
	for attempt := 0; ; attempt++ {
		value, suffix := number.value, ""
		if number.source != numberOfBody {
			value += attempt
		} else if attempt > 0 {
			suffix = fmt.Sprintf("-%d", attempt+1)
		}
		candidate := fmt.Sprintf(p.class.Spec.Naming.NodeName, value) + suffix
		if nameTaken(admissions, candidate) {
			continue
		}
		err := p.Client.Create(ctx, p.newAdmission(namespace, candidate, value, suffix))
		if err == nil {
			return candidate, nil
		}
		if !apierrors.IsAlreadyExists(err) || number.source == numberGiven {
			return "", fmt.Errorf("admit Machine %s as %s: %w", p.machine.Name, candidate, err)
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
func (p machinePass) newAdmission(namespace, candidate string, number int, suffix string) *stationv1alpha1.NodeAdmission {
	admit := p.machine.Spec.Admit
	_, model := p.class.Identity()
	labels, own := admissionLabels(p.class, admit.Labels, number, suffix)
	// Nobody holds the code of this hash: the join gives the admission its code when it runs the installer.
	digest := sha256.Sum256([]byte(rand.Text()))
	return &stationv1alpha1.NodeAdmission{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: candidate,
			Annotations: map[string]string{stationv1alpha1.MachineOwnLabelsAnnotation: strings.Join(own, ",")},
		},
		Spec: stationv1alpha1.NodeAdmissionSpec{
			ClusterID: admit.ClusterID,
			Site:      p.machine.Spec.Site,
			CodeHash:  hex.EncodeToString(digest[:]),
			ExpiresAt: metav1.NewTime(p.Now()),
			Labels:    labels,
			Taints:    p.class.Spec.Taints,
			NodeClass: p.class.Name,
			Serial:    p.machine.Status.Serial,
			IssuedBy:  admit.RequestedBy,
			Machine: &stationv1alpha1.NodeMachine{
				Category: stationv1alpha1.MachineCategoryRobot, Model: model, Body: admit.Labels["rlark.io/robot-body"],
			},
		},
	}
}
