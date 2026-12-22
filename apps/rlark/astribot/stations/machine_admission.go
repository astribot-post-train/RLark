package stations

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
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

// Validate checks the batch request before it resolves the selected cluster.
func (request *MachineAdmissionRequest) Validate() error {
	if request.ClusterID == "" || len(request.Machines) == 0 || len(request.Machines) > 500 {
		return errors.New("cluster_id and 1 to 500 machines are required")
	}
	if request.MachineType == "Server" {
		return errors.New("machines of type Server must use the SSH NodeJoin path")
	}
	if request.MachineType != "" && request.MachineType != "Robot" {
		return errors.New("machine_type must be Robot; Server uses NodeJoin")
	}
	if request.Holder == "" {
		request.Holder = "vendor"
	}
	if request.Holder != "vendor" && request.Holder != "rlark" {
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
		actor: actor, requestedAt: requestedAt.UTC().Format(time.RFC3339), classCache: map[string]*stationv1alpha1.NodeClass{}}
	answers := make([]MachineAdmissionResult, 0, len(request.Machines))
	for _, target := range request.Machines {
		answer := MachineAdmissionResult{Name: target.Name, Error: admission.admit(ctx, target)}
		answer.Admitted = answer.Error == ""
		log.FromContext(ctx).WithName("audit").Info("machine", "action", "admit", "actor", actor, "cluster", request.ClusterID, "machine", target.Name, "admitted", answer.Admitted)
		answers = append(answers, answer)
	}
	return answers
}

type machineAdmission struct {
	request                   MachineAdmissionRequest
	joins                     map[string][]*MachineJoin
	resource, classes, models dynamic.ResourceInterface
	actor, requestedAt        string
	classCache                map[string]*stationv1alpha1.NodeClass
}

// admit writes one Machine's admission and returns why it refused, or "".
func (a machineAdmission) admit(ctx context.Context, target AdmittedMachine) string {
	object, err := a.resource.Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "no such machine"
	}
	if err != nil {
		return "Machine request failed"
	}
	view := MachineView(object, a.joins, nil)
	switch {
	case view.Joining:
		return "the machine is being joined to cluster " + view.AdmitClusterID + " already, as " + view.RequestedBy + " asked at " + view.RequestedAt
	case !view.Admissible:
		return "the machine cannot be admitted as it is"
	case target.Number != nil && view.NodeName != "":
		return "the machine is " + view.NodeName + " already and keeps its number"
	}
	className := cmp.Or(a.request.NodeClass, view.NodeClass)
	if className == "" {
		return "a Robot admission requires node_class; Server machines use NodeJoin"
	}
	class, refusal := a.class(ctx, className)
	if refusal != "" {
		return refusal
	}
	model, refusal := a.checkAgainstClass(ctx, view, class)
	if refusal != "" {
		return refusal
	}
	admit, refusal := a.admitSpec(target, view, class, model)
	if refusal != "" {
		return refusal
	}
	if err := unstructured.SetNestedMap(object.Object, admit, "spec", "admit"); err != nil {
		return "Machine request failed"
	}
	if _, err := a.resource.Update(ctx, object, metav1.UpdateOptions{}); apierrors.IsConflict(err) {
		return "the machine changed meanwhile; try again"
	} else if err != nil {
		log.FromContext(ctx).Error(err, "admit Machine", "machine", target.Name)
		return "Machine request failed"
	}
	return ""
}

// checkAgainstClass checks the Machine against its Robot class (kind, the class it declares, its host key) and answers the
// model it is admitted as, or why it is refused.
func (a machineAdmission) checkAgainstClass(ctx context.Context, view Machine, class *stationv1alpha1.NodeClass) (string, string) {
	classModel := ClassModel(class.Spec.Model, class.Spec.Labels)
	fingerprints := ptr.Deref(class.Spec.Discovery, stationv1alpha1.NodeClassDiscovery{}).HostKeyFingerprints
	model := cmp.Or(a.request.MachineModel, classModel)
	switch {
	case class.Spec.Kind != "" && class.Spec.Kind != stationv1alpha1.MachineCategoryRobot:
		return "", "NodeClass " + class.Name + " is not a Robot profile"
	case view.NodeClass != "" && view.NodeClass != class.Name:
		return "", "the selected NodeClass does not match this candidate"
	// A Machine no class recognises is admitted on the administrator's word, for the key it was scanned with.
	case view.HostKeyFingerprint == "":
		return "", "the machine has no scanned host key"
	// station-controller asks a robot's entry device for its ED25519 key only.
	case view.NodeClass == "" && view.HostKeyAlgorithm != "ssh-ed25519":
		return "", "the machine's scanned host key is not ED25519; a robot's is"
	case view.NodeClass != "" && !slices.Contains(fingerprints, view.HostKeyFingerprint):
		return "", "the candidate host key is not declared by the selected Robot class"
	case classModel != "" && model != classModel:
		return "", "the selected model does not match NodeClass " + class.Name
	case model == "":
		return "", "machine_model is required for a Robot admission"
	case classModel != "":
		return model, ""
	}
	if _, err := a.models.Get(ctx, model, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return "", "unknown RobotModel " + model
	} else if err != nil {
		return "", "RobotModel request failed"
	}
	return model, ""
}

// admitSpec is the Machine's spec.admit, or why the request's labels are refused.
func (a machineAdmission) admitSpec(target AdmittedMachine, view Machine, class *stationv1alpha1.NodeClass, model string) (map[string]interface{}, string) {
	admit := map[string]interface{}{"clusterID": a.request.ClusterID, "type": "Robot", "nodeClass": class.Name, "model": model,
		"holder": a.request.Holder, "requestedBy": a.actor, "requestedAt": a.requestedAt}
	if view.NodeClass == "" {
		admit["hostKeyFingerprint"] = view.HostKeyFingerprint
	}
	if target.Number != nil {
		admit["number"] = *target.Number
	}
	if len(a.request.Labels) > 0 {
		labels := map[string]interface{}{}
		for key, value := range a.request.Labels {
			if _, declared := class.Spec.Labels[key]; !declared {
				return nil, "label " + key + " is not one NodeClass " + class.Name + " declares"
			}
			labels[key] = value
		}
		admit["labels"] = labels
	}
	return admit, ""
}

// class reads a NodeClass once per batch.
func (a machineAdmission) class(ctx context.Context, name string) (*stationv1alpha1.NodeClass, string) {
	if class := a.classCache[name]; class != nil {
		return class, ""
	}
	object, err := a.classes.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, "no such NodeClass " + name
	}
	class := &stationv1alpha1.NodeClass{}
	if err == nil {
		err = runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, class)
	}
	if err != nil {
		return nil, "NodeClass request failed"
	}
	a.classCache[name] = class
	return class, ""
}
