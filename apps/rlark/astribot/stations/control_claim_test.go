package stations

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// The holders have a minute to renew after the Gateway starts, and another after the first list its upstream answers
// again: that list ends nothing.
func TestSweepLeavesHoldersAMinuteAfterAStartAndAnOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		down := func() bool { // the lists at 70 s and 130 s fail
			since := time.Since(start)
			return since > 65*time.Second && since < 135*time.Second
		}
		var ended []time.Duration
		routes := ControlRoutes{NodeStore: NodeStore{
			ListNodes: func(_ context.Context, _ string, options metav1.ListOptions) (*rlarkv1alpha1.NodeList, error) {
				if options.LabelSelector != RobotClaimLabel {
					t.Errorf("Nodes listed by %q", options.LabelSelector)
				}
				if down() {
					return nil, errors.New("unreachable")
				}
				overdue := metav1.ObjectMeta{Name: "r1", Labels: map[string]string{RobotClaimLabel: "run-a"}}
				return &rlarkv1alpha1.NodeList{Items: []rlarkv1alpha1.Node{{ObjectMeta: overdue}}}, nil
			},
			PatchNode: func(context.Context, string, string, []byte) (*rlarkv1alpha1.Node, error) {
				ended = append(ended, time.Since(start))
				return nil, nil
			},
		}}
		ctx, cancel := context.WithTimeout(t.Context(), 265*time.Second)
		defer cancel()
		routes.SweepClaims(ctx)
		want := []time.Duration{60 * time.Second, 250 * time.Second, 260 * time.Second}
		if !slices.Equal(ended, want) {
			t.Fatalf("claims ended at %v, want %v", ended, want)
		}
	})
}
