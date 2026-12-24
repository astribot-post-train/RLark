package stations

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

var RobotModelsResource = stationv1alpha1.GroupVersion.WithResource("robotmodels")

// RobotModelRoutes holds the data readers for the administrator model catalog.
type RobotModelRoutes struct {
	Station                                               dynamic.Interface
	NodeClasses, Nodes, Enrollments, Machines, Admissions schema.GroupVersionResource
	MachineNamespace                                      string
	NodeJoinModels                                        func(context.Context) ([]string, error)
	// Capabilities is what the console may show of a model's bodies (the station's body-state handler's).
	Capabilities func(model string) json.RawMessage
}

func (r RobotModelRoutes) Register(admin *gin.RouterGroup) {
	admin.GET("/station/robot-models", r.list)
	admin.DELETE("/station/robot-models/:name", r.remove)
}

type robotModelReferenceCounts struct {
	NodeClasses    int `json:"nodeClasses"`
	Nodes          int `json:"nodes"`
	Machines       int `json:"machines"`
	NodeAdmissions int `json:"nodeAdmissions"`
	NodeJoins      int `json:"nodeJoins"`
}

type robotModelView struct {
	Name         string                    `json:"name"`
	DisplayName  string                    `json:"displayName,omitempty"`
	Vendor       string                    `json:"vendor,omitempty"`
	Description  string                    `json:"description,omitempty"`
	References   robotModelReferenceCounts `json:"references"`
	Capabilities json.RawMessage           `json:"capabilities,omitempty"`
}

// robotModelReferences counts references per model name. An object without a model counts under "", which no
// RobotModel is named.
type robotModelReferences map[string]*robotModelReferenceCounts

func (references robotModelReferences) of(model string) *robotModelReferenceCounts {
	if references[model] == nil {
		references[model] = &robotModelReferenceCounts{}
	}
	return references[model]
}

// allReferences lists each referencing resource once.
func (r RobotModelRoutes) allReferences(ctx context.Context) (robotModelReferences, error) {
	references := robotModelReferences{}
	classes, err := typedobject.List[stationv1alpha1.NodeClass](ctx, r.Station.Resource(r.NodeClasses), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for _, class := range classes {
		references.of(ClassModel(class.Spec.Model, class.Spec.Labels)).NodeClasses++
	}
	if err := r.countNodes(ctx, references); err != nil {
		return nil, err
	}
	machines, err := typedobject.List[stationv1alpha1.Machine](ctx, r.Station.Resource(r.Machines).Namespace(r.MachineNamespace), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for _, machine := range machines {
		admitted := ptr.Deref(machine.Spec.Admit, stationv1alpha1.MachineAdmit{}).Model
		observed := ptr.Deref(machine.Status.ObservedIdentity, stationv1alpha1.NodeIdentityObservation{}).Model
		references.of(admitted).Machines++
		if observed != admitted {
			references.of(observed).Machines++
		}
	}
	admissions, err := typedobject.List[stationv1alpha1.NodeAdmission](ctx, r.Station.Resource(r.Admissions), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for _, admission := range admissions {
		if admission.Spec.Machine != nil {
			references.of(admission.Spec.Machine.Model).NodeAdmissions++
		}
	}
	joined, err := r.NodeJoinModels(ctx)
	if err != nil {
		return nil, err
	}
	for _, model := range joined {
		references.of(model).NodeJoins++
	}
	return references, nil
}

// countNodes counts the site nodes of each model, each once, by its Node or its NetworkEnrollment.
func (r RobotModelRoutes) countNodes(ctx context.Context, references robotModelReferences) error {
	type nodeOfModel struct{ model, namespace, name string }
	seen := map[nodeOfModel]bool{}
	nodes, err := typedobject.List[metav1.PartialObjectMetadata](ctx, r.Station.Resource(r.Nodes), metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, node := range nodes {
		seen[nodeOfModel{node.Labels[stationv1alpha1.RobotModelLabel], node.Namespace, node.Name}] = true
		seen[nodeOfModel{node.Labels[stationv1alpha1.MachineModelLabel], node.Namespace, node.Name}] = true
	}
	enrollments, err := typedobject.List[stationv1alpha1.NetworkEnrollment](ctx, r.Station.Resource(r.Enrollments), metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, enrollment := range enrollments {
		seen[nodeOfModel{enrollment.Labels[stationv1alpha1.RobotModelLabel], enrollment.Namespace, enrollment.Name}] = true
		if observation := enrollment.Status.Observation; observation != nil && observation.Identity != nil {
			seen[nodeOfModel{observation.Identity.Model, enrollment.Namespace, enrollment.Name}] = true
		}
	}
	for node := range seen {
		references.of(node.model).Nodes++
	}
	return nil
}

func (r RobotModelRoutes) list(c *gin.Context) {
	ctx := c.Request.Context()
	models, err := typedobject.List[stationv1alpha1.RobotModel](ctx, r.Station.Resource(RobotModelsResource), metav1.ListOptions{})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "RobotModel request failed"})
		return
	}
	references, err := r.allReferences(ctx)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "RobotModel reference request failed"})
		return
	}
	items := make([]robotModelView, 0, len(models))
	for _, model := range models {
		items = append(items, robotModelView{
			Name: model.Name, DisplayName: model.Spec.DisplayName, Vendor: model.Spec.Vendor,
			Description: model.Spec.Description, References: *references.of(model.Name), Capabilities: r.Capabilities(model.Name),
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (r RobotModelRoutes) remove(c *gin.Context) {
	ctx, name := c.Request.Context(), c.Param("name")
	references, err := r.allReferences(ctx)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "RobotModel reference request failed"})
		return
	}
	if counts := *references.of(name); counts.NodeClasses+counts.Nodes+counts.Machines+counts.NodeAdmissions+counts.NodeJoins > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "RobotModel is referenced and cannot be deleted", "references": counts})
		return
	}
	err = r.Station.Resource(RobotModelsResource).Delete(ctx, name, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		c.JSON(http.StatusNotFound, gin.H{"error": "RobotModel not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "RobotModel could not be deleted"})
		return
	}
	c.Status(http.StatusNoContent)
	c.Writer.WriteHeaderNow()
}
