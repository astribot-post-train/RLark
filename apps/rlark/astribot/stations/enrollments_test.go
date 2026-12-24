package stations

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

func TestMergeNodeKeepsTheOrderOfConditionsAndTakesTheNodes(t *testing.T) {
	record := &stationv1alpha1.NetworkEnrollment{Status: stationv1alpha1.NetworkEnrollmentStatus{Node: &stationv1alpha1.NetworkEnrollmentNode{
		Conditions: []metav1.Condition{{Type: "NetworkVerified", Status: "True"}, {Type: "RLarkLinked", Status: "False"}}}}}
	node := &rlarkv1alpha1.Node{Status: rlarkv1alpha1.NodeStatus{
		Conditions: []metav1.Condition{{Type: "Ready", Status: "True"}, {Type: "RLarkLinked", Status: "True"}}}}
	MergeNode(record, node)
	require.Equal(t, []metav1.Condition{{Type: "NetworkVerified", Status: "True"}, {Type: "RLarkLinked", Status: "True"}, {Type: "Ready", Status: "True"}},
		record.Status.Node.Conditions)
}

func TestAlertSeverityTakesAFailedSelfCheckFromItsLabel(t *testing.T) {
	for state, want := range map[string]int{"failed": 3, "ok": 0, "pending": 0} {
		record := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"rlark.io/self-check-state": state}}}
		require.Equal(t, want, AlertSeverity(record), state)
	}
}
