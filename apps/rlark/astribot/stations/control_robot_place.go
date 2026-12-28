package stations

import (
	"fmt"
	"regexp"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

const (
	// RobotPlaceLabel is where in the hall a robot stands, "row-number" as 2-3, set by people for a robot that cannot
	// read it off the tags on its hands (placetags; the Addon s1u-robot writes that as rlark.io/place).
	RobotPlaceLabel   = "rlark.io/robot-place"
	robotPlaceRefused = "a robot's place is set through PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-place"
)

// robotPlacePattern is a place that has tags: placetags.MaxRows rows of five.
var robotPlacePattern = regexp.MustCompile(`^(2[0-4]|1[0-9]|[1-9])-[1-5]$`)

// setPlace answers PUT nodes/{name}/robot-place: where a robot stands, one robot to a place in its cluster; "" takes it off.
func (r ControlRoutes) setPlace(c *gin.Context) {
	var request struct {
		Place *string `json:"place"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Place == nil ||
		*request.Place != "" && !robotPlacePattern.MatchString(*request.Place) {
		r.RespondError(c, refuse.Malformed("place must be row-number, 1-1 to 24-5, or an empty string"))
		return
	}
	place := *request.Place
	r.writeNode(c, "robot place", func(node *rlarkv1alpha1.Node) (nodeWrite, error) {
		if refused := notRobot(node); refused != nil {
			return nodeWrite{}, refused
		}
		was := node.Labels[RobotPlaceLabel]
		write := nodeWrite{metadata: map[string]any{"labels": map[string]any{RobotPlaceLabel: nil}}, audit: []any{"was", was, "now", place}}
		if place == "" {
			return write, nil
		}
		there, err := r.ListNodes(c.Request.Context(), node.Namespace, metav1.ListOptions{LabelSelector: RobotPlaceLabel + "=" + place})
		if err != nil {
			return nodeWrite{}, err
		}
		for _, other := range there.Items {
			if other.Name != node.Name {
				return nodeWrite{}, refuse.Conflict(fmt.Sprintf("%s stands at %s", other.Name, place))
			}
		}
		write.metadata["labels"] = map[string]any{RobotPlaceLabel: place}
		return write, nil
	})
}
