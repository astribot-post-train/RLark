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

func TestAlertSeverityTakesAFailedSelfCheckFromLabelOrCondition(t *testing.T) {
	selfCheck := func(status metav1.ConditionStatus) *stationv1alpha1.NetworkEnrollment {
		return &stationv1alpha1.NetworkEnrollment{Status: stationv1alpha1.NetworkEnrollmentStatus{Node: &stationv1alpha1.NetworkEnrollmentNode{
			State: stationv1alpha1.NodeStateBound, Conditions: []metav1.Condition{{Type: "SelfCheck", Status: status}}}}}
	}
	require.Equal(t, 3, AlertSeverity(selfCheck(metav1.ConditionFalse)))
	require.Equal(t, 0, AlertSeverity(selfCheck(metav1.ConditionTrue)))
	labelled := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"rlark.io/self-check-state": "failed"}}}
	require.Equal(t, 3, AlertSeverity(labelled))
}
