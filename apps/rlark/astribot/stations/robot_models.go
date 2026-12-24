package stations

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"

	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

var RobotModelsResource = stationv1alpha1.GroupVersion.WithResource("robotmodels")

// RobotModelRoutes holds the data readers for the administrator model catalog.
type RobotModelRoutes struct {
	Station        dynamic.Interface
	NodeJoinModels func(context.Context) ([]string, error)
	// Capabilities is what the console may show of a model's bodies (the station's body-state handler's).
	Capabilities func(model string) json.RawMessage
}

func (r RobotModelRoutes) Register(admin *gin.RouterGroup) {
	admin.GET("/station/robot-models", r.list)
	admin.DELETE("/station/robot-models/:name", r.remove)
}

type robotModelView struct {
	Name         string                    `json:"name"`
	DisplayName  string                    `json:"displayName,omitempty"`
	Vendor       string                    `json:"vendor,omitempty"`
	Description  string                    `json:"description,omitempty"`
	References   robotModelReferenceCounts `json:"references"`
	Capabilities json.RawMessage           `json:"capabilities,omitempty"`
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
