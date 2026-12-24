package stations

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/utils/ptr"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

type MachineAdmissionRequest struct {
	ClusterID    string            `json:"cluster_id"`
	Machines     []AdmittedMachine `json:"machines"`
	NodeClass    string            `json:"node_class,omitempty"`
	MachineType  string            `json:"machine_type,omitempty"`
	MachineModel string            `json:"machine_model,omitempty"`
	// Labels replace, for these machines, the values of labels their class declares.
	Labels map[string]string `json:"labels,omitempty"`
	// Holder is who holds the robots once they have joined: vendor (the default; nothing of the robot's
	// own software is touched until RLark is told to take it over) or rlark.
	Holder string `json:"holder,omitempty"`
}

// AdmittedMachine is one Machine of the batch. Number is the number its node
// and Station are to have; without it the machine takes the first free one.
type AdmittedMachine struct {
	Name   string `json:"name"`
	Number *int64 `json:"number,omitempty"`
}

type MachineAdmissionResult struct {
	Name     string `json:"name"`
	Admitted bool   `json:"admitted"`
	Error    string `json:"error,omitempty"`
}

// Validate checks the batch request before it resolves the selected cluster, and gives it the default holder.
func (request *MachineAdmissionRequest) Validate() error {
	if request.ClusterID == "" || len(request.Machines) == 0 || len(request.Machines) > 500 {
		return errors.New("cluster_id and 1 to 500 machines are required")
	}
	if request.MachineType == string(stationv1alpha1.MachineCategoryServer) {
		return errors.New("machines of type Server must use the SSH NodeJoin path")
	}
	if request.MachineType != "" && request.MachineType != string(stationv1alpha1.MachineCategoryRobot) {
		return errors.New("machine_type must be Robot; Server uses NodeJoin")
	}
	request.Holder = cmp.Or(request.Holder, RobotHeldVendor)
	if request.Holder != RobotHeldVendor && request.Holder != RobotHeldRLark {
		return errors.New("holder must be vendor or rlark")
	}
	numbers := map[int64]bool{}
	for _, machine := range request.Machines {
		if machine.Number == nil {
			continue
		}
		if *machine.Number < 0 || *machine.Number > 999 {
			return errors.New("number must be 0 to 999")
		}
		if numbers[*machine.Number] {
			return fmt.Errorf("number %d is given to two machines", *machine.Number)
		}
		numbers[*machine.Number] = true
	}
	for key, value := range request.Labels {
		if len(validation.IsQualifiedName(key)) > 0 || len(validation.IsValidLabelValue(value)) > 0 {
			return errors.New("labels must be valid Kubernetes labels")
		}
	}
	return nil
}

// AdmitMachines records the administrator's admission decision independently for
// each selected Machine. The HTTP adapter authorizes the destination cluster.
func AdmitMachines(ctx context.Context, request MachineAdmissionRequest, joins map[string][]*MachineJoin,
	resource, classes, models dynamic.ResourceInterface, actor string, requestedAt time.Time) []MachineAdmissionResult {
	admission := machineAdmission{request: request, joins: joins, resource: resource, classes: classes, models: models,
		actor: actor, requestedAt: metav1.NewTime(requestedAt), classCache: map[string]*stationv1alpha1.NodeClass{}}
	answers := make([]MachineAdmissionResult, 0, len(request.Machines))
	for _, target := range request.Machines {
		answer := MachineAdmissionResult{Name: target.Name, Admitted: true}
		if err := admission.admit(ctx, target); err != nil {
			answer.Admitted, answer.Error = false, err.Error()
		}
		log.FromContext(ctx).WithName("audit").Info("machine", "action", "admit", "actor", actor,
			"cluster", request.ClusterID, "machine", target.Name, "admitted", answer.Admitted)
		answers = append(answers, answer)
	}
	return answers
}

// errMachineRequest is a request to the management API that failed; why is not the caller's to read.
var errMachineRequest = errors.New("Machine request failed")

type machineAdmission struct {
	request                   MachineAdmissionRequest
	joins                     map[string][]*MachineJoin
	resource, classes, models dynamic.ResourceInterface
	actor                     string
	requestedAt               metav1.Time
	classCache                map[string]*stationv1alpha1.NodeClass
}

// admit writes one Machine's admission, or returns why it is refused.
func (a machineAdmission) admit(ctx context.Context, target AdmittedMachine) error {
	object, err := a.resource.Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return errors.New("no such machine")
	}
	if err != nil {
		return errMachineRequest
	}
	admit, err := a.judge(ctx, target, MachineView(object, a.joins, nil))
	if err != nil {
		return err
	}
	written, err := typedobject.Encode(admit)
	if err != nil {
		return errMachineRequest
	}
	if err := unstructured.SetNestedMap(object.Object, written.Object, "spec", "admit"); err != nil {
		return errMachineRequest
	}
	_, err = a.resource.Update(ctx, object, metav1.UpdateOptions{})
	if apierrors.IsConflict(err) {
		return errors.New("the machine changed meanwhile; try again")
	}
	if err != nil {
		log.FromContext(ctx).Error(err, "admit Machine", "machine", target.Name)
		return errMachineRequest
	}
	return nil
}

// judge is the spec.admit the Machine is to get, or why it cannot be admitted as the request asks.
func (a machineAdmission) judge(ctx context.Context, target AdmittedMachine, view Machine) (*stationv1alpha1.MachineAdmit, error) {
	switch {
	case view.Joining:
		return nil, fmt.Errorf("the machine is being joined to cluster %s already, as %s asked at %s", view.AdmitClusterID, view.RequestedBy, view.RequestedAt)
	case !view.Admissible:
		return nil, errors.New("the machine cannot be admitted as it is")
	case target.Number != nil && view.NodeName != "":
		return nil, fmt.Errorf("the machine is %s already and keeps its number", view.NodeName)
	}
	className := cmp.Or(a.request.NodeClass, view.NodeClass)
	if className == "" {
		return nil, errors.New("a Robot admission requires node_class; Server machines use NodeJoin")
	}
	class, err := a.class(ctx, className)
	if err != nil {
		return nil, err
	}
	if err := checkClass(view, class); err != nil {
		return nil, err
	}
	model, err := a.model(ctx, class)
	if err != nil {
		return nil, err
	}
	return a.admitSpec(target, view, class, model)
}

// checkClass refuses a Machine that is not of the Robot class: by its kind, the class it declares or its host key.
func checkClass(view Machine, class *stationv1alpha1.NodeClass) error {
	switch {
	case class.Spec.Kind != "" && class.Spec.Kind != stationv1alpha1.MachineCategoryRobot:
		return fmt.Errorf("NodeClass %s is not a Robot profile", class.Name)
	case view.NodeClass != "" && view.NodeClass != class.Name:
		return errors.New("the selected NodeClass does not match this candidate")
	case view.HostKeyFingerprint == "":
		return errors.New("the machine has no scanned host key")
	}
	if view.NodeClass == "" {
		// A Machine no class recognises is admitted on the administrator's word, for the key it was scanned with.
		// station-controller asks a robot's entry device for its ED25519 key only.
		if view.HostKeyAlgorithm != "ssh-ed25519" {
			return errors.New("the machine's scanned host key is not ED25519; a robot's is")
		}
		return nil
	}
	if discovery := class.Spec.Discovery; discovery == nil || !slices.Contains(discovery.HostKeyFingerprints, view.HostKeyFingerprint) {
		return errors.New("the candidate host key is not declared by the selected Robot class")
	}
	return nil
}

// model is the RobotModel the Machine is admitted as, its class's or the request's, or why it is refused.
func (a machineAdmission) model(ctx context.Context, class *stationv1alpha1.NodeClass) (string, error) {
	requested := a.request.MachineModel
	_, declared := class.Identity()
	if declared != "" {
		if requested != "" && requested != declared {
			return "", fmt.Errorf("the selected model does not match NodeClass %s", class.Name)
		}
		return declared, nil
	}
	if requested == "" {
		return "", errors.New("machine_model is required for a Robot admission")
	}
	_, err := a.models.Get(ctx, requested, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", fmt.Errorf("unknown RobotModel %s", requested)
	}
	if err != nil {
		return "", errors.New("RobotModel request failed")
	}
	return requested, nil
}

// admitSpec is the Machine's spec.admit, or why the request's labels are refused.
func (a machineAdmission) admitSpec(target AdmittedMachine, view Machine, class *stationv1alpha1.NodeClass, model string) (*stationv1alpha1.MachineAdmit, error) {
	for key := range a.request.Labels {
		if _, declared := class.Spec.Labels[key]; !declared {
			return nil, fmt.Errorf("label %s is not one NodeClass %s declares", key, class.Name)
		}
	}
	admit := &stationv1alpha1.MachineAdmit{
		ClusterID: a.request.ClusterID, Type: stationv1alpha1.MachineCategoryRobot, NodeClass: class.Name, Model: model,
		Labels: a.request.Labels, Holder: a.request.Holder, RequestedBy: a.actor, RequestedAt: a.requestedAt,
	}
	if view.NodeClass == "" {
		admit.HostKeyFingerprint = view.HostKeyFingerprint
	}
	if target.Number != nil {
		admit.Number = ptr.To(int32(*target.Number))
	}
	return admit, nil
}

// class reads a NodeClass once per batch.
func (a machineAdmission) class(ctx context.Context, name string) (*stationv1alpha1.NodeClass, error) {
	if class := a.classCache[name]; class != nil {
		return class, nil
	}
	class, err := typedobject.Get[stationv1alpha1.NodeClass](ctx, a.classes, name)
	if apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("no such NodeClass %s", name)
	}
	if err != nil {
		return nil, errors.New("NodeClass request failed")
	}
	a.classCache[name] = &class
	return &class, nil
}
