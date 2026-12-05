package stationops

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestMemberRobotPatchRejectsReplacedNodeAndDeduplicatesRestart(t *testing.T) {
	ctx := t.Context()
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "robot", UID: types.UID("original"), ResourceVersion: "1",
		Labels: map[string]string{"rlark.io/robot-model": "s1u", stationControlReady: "original", stationRestartReady: "original"},
	}}
	client := fake.NewSimpleClientset(node)
	nodes := client.CoreV1().Nodes()
	robot := MemberRobot{Nodes: nodes, Name: node.Name, IssuedAt: time.Now()}

	if err := robot.Restart(ctx, "original", "retry"); err != nil {
		t.Fatal(err)
	}
	updated, err := nodes.Get(ctx, node.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	restart := updated.Labels[stationLabelPrefix+"restart"]
	if restart == "" || updated.Labels[stationLabelPrefix+"restart-uid"] != "original" {
		t.Fatalf("restart intent lacks the bound UID: %v", updated.Labels)
	}
	client.ClearActions()
	if err := robot.Restart(ctx, "original", "retry"); err != nil {
		t.Fatalf("same request: %v", err)
	}
	if err := robot.Restart(ctx, "original", "different"); !errors.Is(err, ErrConflict) {
		t.Fatalf("unfinished request conflict = %v", err)
	}
	for _, action := range client.Actions() {
		if action.Matches("patch", "nodes") {
			t.Fatal("repeated or conflicting restart patched the node")
		}
	}
	client.PrependReactor("patch", "nodes", func(ktesting.Action) (bool, runtime.Object, error) {
		replacement := node.DeepCopy()
		replacement.UID, replacement.ResourceVersion = "replacement", "2"
		// The fake tracker applies the real JSON Patch after the name has been reused.
		return false, nil, client.Tracker().Update(corev1.SchemeGroupVersion.WithResource("nodes"), replacement, "")
	})
	if err := robot.Power(ctx, "original", "ready"); err == nil {
		t.Fatal("power intent reached a same-name node after replacement during patch")
	}
	updated, err = nodes.Get(context.Background(), node.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if updated.UID != "replacement" || updated.Labels[stationLabelPrefix+"power"] != "" {
		t.Fatalf("replacement was changed: %v", updated.ObjectMeta)
	}
}
