package stations

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

var RobotModelsResource = schema.GroupVersionResource{Group: "station.rlark.io", Version: "v1alpha1", Resource: "robotmodels"}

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

// allReferences lists each referencing resource once and counts references per model name.
func (r RobotModelRoutes) allReferences(ctx context.Context) (map[string]robotModelReferenceCounts, error) {
	counts := map[string]robotModelReferenceCounts{}
	bump := func(model string, inc func(*robotModelReferenceCounts)) {
		if model == "" {
			return
		}
		entry := counts[model]
		inc(&entry)
		counts[model] = entry
	}
	classes, err := r.Station.Resource(r.NodeClasses).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for i := range classes.Items {
		var class stationv1alpha1.NodeClass
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(classes.Items[i].Object, &class)
		_, model := class.Identity()
		bump(model, func(c *robotModelReferenceCounts) { c.NodeClasses++ })
	}
	nodeCounts, err := r.nodeReferences(ctx)
	if err != nil {
		return nil, err
	}
	for model, n := range nodeCounts {
		bump(model, func(c *robotModelReferenceCounts) { c.Nodes = n })
	}
	machines, err := r.Station.Resource(r.Machines).Namespace(r.MachineNamespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for i := range machines.Items {
		var machine stationv1alpha1.Machine
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(machines.Items[i].Object, &machine)
		admit, observed := "", ""
		if machine.Spec.Admit != nil {
			admit = machine.Spec.Admit.Model
		}
		if machine.Status.ObservedIdentity != nil {
			observed = machine.Status.ObservedIdentity.Model
		}
		bump(admit, func(c *robotModelReferenceCounts) { c.Machines++ })
		if observed != admit {
			bump(observed, func(c *robotModelReferenceCounts) { c.Machines++ })
		}
	}
	admissions, err := r.Station.Resource(r.Admissions).Namespace("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for i := range admissions.Items {
		var admission stationv1alpha1.NodeAdmission
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(admissions.Items[i].Object, &admission)
		if admission.Spec.Machine != nil {
			bump(admission.Spec.Machine.Model, func(c *robotModelReferenceCounts) { c.NodeAdmissions++ })
		}
	}
	models, err := r.NodeJoinModels(ctx)
	if err != nil {
		return nil, err
	}
	for _, installed := range models {
		bump(installed, func(c *robotModelReferenceCounts) { c.NodeJoins++ })
	}
	return counts, nil
}

// nodeReferences counts the site nodes of each model, each once, by its Node or its NetworkEnrollment.
func (r RobotModelRoutes) nodeReferences(ctx context.Context) (map[string]int, error) {
	seen := map[string]map[string]struct{}{}
	record := func(model, key string) {
		if model == "" {
			return
		}
		if seen[model] == nil {
			seen[model] = map[string]struct{}{}
		}
		seen[model][key] = struct{}{}
	}
	nodes, err := r.Station.Resource(r.Nodes).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for i := range nodes.Items {
		item, labels := &nodes.Items[i], nodes.Items[i].GetLabels()
		key := item.GetNamespace() + "/" + item.GetName()
		record(labels[stationv1alpha1.RobotModelLabel], key)
		record(labels["station.rlark.io/machine-model"], key)
	}
	enrollments, err := r.Station.Resource(r.Enrollments).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for i := range enrollments.Items {
		var enrollment stationv1alpha1.NetworkEnrollment
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(enrollments.Items[i].Object, &enrollment)
		key := enrollment.Namespace + "/" + enrollment.Name
		record(enrollment.Labels[stationv1alpha1.RobotModelLabel], key)
		if enrollment.Status.Observation != nil && enrollment.Status.Observation.Identity != nil {
			record(enrollment.Status.Observation.Identity.Model, key)
		}
	}
	counts := make(map[string]int, len(seen))
	for model, keys := range seen {
		counts[model] = len(keys)
	}
	return counts, nil
}

func (r RobotModelRoutes) list(c *gin.Context) {
	ctx := c.Request.Context()
	list, err := r.Station.Resource(RobotModelsResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "RobotModel request failed"})
		return
	}
	references, err := r.allReferences(ctx)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "RobotModel reference request failed"})
		return
	}
	items := make([]robotModelView, 0, len(list.Items))
	for i := range list.Items {
		var model stationv1alpha1.RobotModel
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(list.Items[i].Object, &model)
		items = append(items, robotModelView{
			Name: model.Name, DisplayName: model.Spec.DisplayName, Vendor: model.Spec.Vendor,
			Description: model.Spec.Description, References: references[model.Name], Capabilities: r.Capabilities(model.Name),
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
	if counts := references[name]; counts.NodeClasses+counts.Nodes+counts.Machines+counts.NodeAdmissions+counts.NodeJoins > 0 {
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
