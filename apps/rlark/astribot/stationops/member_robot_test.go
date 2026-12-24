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
	write := func(kind commandKind, value, id string) error {
		t.Helper()
		target := Target{ClusterID: "cluster-a", Name: node.Name, NodeUID: "original"}
		next, err := commandIntent(Command{Request: Request{Target: target, ID: id}, Kind: kind, Value: value}, robot.IssuedAt)
		if err != nil {
			t.Fatal(err)
		}
		return robot.write(ctx, "original", next)
	}

	if err := write("machine-restart", "", "retry"); err != nil {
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
	if err := write("machine-restart", "", "retry"); err != nil {
		t.Fatalf("same request: %v", err)
	}
	if err := write("machine-restart", "", "different"); !errors.Is(err, ErrConflict) {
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
	if err := write("power", "ready", "power"); err == nil {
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

func TestIntentOrder(t *testing.T) {
	const uid = "original"
	power, hold, restart := stationLabelPrefix+"power", stationLabelPrefix+"hold", stationLabelPrefix+"restart"
	for name, test := range map[string]struct {
		labels    map[string]string
		next      intent
		unchanged bool
		refused   bool
	}{
		"first intent":                      {map[string]string{}, intent{kind: "power", value: "off.100"}, false, false},
		"same power intent is written":      {map[string]string{power: "off.100", power + "-uid": uid}, intent{kind: "power", value: "off.100"}, false, false},
		"newer power intent":                {map[string]string{power: "off.100"}, intent{kind: "power", value: "ready.101"}, false, false},
		"older power intent":                {map[string]string{power: "off.100"}, intent{kind: "power", value: "ready.99"}, false, true},
		"power intent of the same time":     {map[string]string{power: "off.100"}, intent{kind: "power", value: "ready.100"}, false, true},
		"stop of the same time":             {map[string]string{stationLabelPrefix + "pose": "home.100"}, intent{kind: "pose", value: "stop.100"}, false, false},
		"unreadable intent is replaced":     {map[string]string{power: "off"}, intent{kind: "power", value: "ready.1"}, false, false},
		"same hold revision":                {map[string]string{hold: "a.5.900", hold + "-uid": uid}, intent{kind: "hold", value: "a.5.900"}, true, false},
		"newer hold revision":               {map[string]string{hold: "a.5.900"}, intent{kind: "hold", value: "a.6.0"}, false, false},
		"hold revision not newer":           {map[string]string{hold: "a.5.900"}, intent{kind: "hold", value: "b.5.901"}, false, true},
		"same restart":                      {map[string]string{restart: "one", restart + "-uid": uid}, intent{kind: "restart", value: "one"}, true, false},
		"restart of the Node before":        {map[string]string{restart: "one", restart + "-uid": "other"}, intent{kind: "restart", value: "two"}, false, false},
		"restart while another is pending":  {map[string]string{restart: "one", restart + "-uid": uid}, intent{kind: "restart", value: "two"}, false, true},
		"restart after a completed restart": {map[string]string{restart: "one", restart + "-uid": uid, restartCompletedLabel: "one"}, intent{kind: "restart", value: "two"}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			unchanged, err := checkOrder(test.labels, uid, test.next)
			if unchanged != test.unchanged || errors.Is(err, ErrConflict) != test.refused {
				t.Fatalf("unchanged %v, error %v", unchanged, err)
			}
		})
	}
}
