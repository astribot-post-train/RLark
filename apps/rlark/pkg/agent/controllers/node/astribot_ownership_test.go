package node

import (
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

func TestManagementOwnedNodeLabels(t *testing.T) {
	t.Cleanup(func() { siteOwnedLabels = nil })
	for _, entry := range []string{"", "robot-body", "kubernetes.io/hostname", "node-role.kubernetes.io/", "node.k8s.io/x", "/x"} {
		if err := SetManagementOwnedLabels([]string{entry}); err == nil {
			t.Errorf("entry %q was accepted", entry)
		}
	}
	if err := SetManagementOwnedLabels([]string{"fleet.astribot/robot-body", "site.example/"}); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]bool{
		"rlark.io/node-category": true, "rlark.io/node-category-robot": true,
		"rlark.io/robot-model": true, "rlark.io/robot-body": true, "rlark.io/robot-id": true,
		"fleet.astribot/robot-body": true, "site.example/anything": true,
		"rlark.io/restart-request": true, "rlark.io/accelerator": true, "rlark.io/station": true,
		// What a machine reports of its rollout and restarts, and of its cameras, is its own.
		"rlark.io/rollout-state": false, "rlark.io/node-profile-state": false, "rlark.io/camera-state": false,
		// What a node says of itself stays the node's.
		"fleet.astribot/robot-body-state": false, "fleet.astribot/orin-state": false, "fleet.astribot/node-profile-state": false,
		"rlark.io/enabled": false, "rlark.io/cluster-id": false, "kubernetes.io/hostname": false,
	} {
		if got := isManagementOwnedNodeLabel(key); got != want {
			t.Errorf("%s: owned by the management Node = %v, want %v", key, got, want)
		}
	}
}

// Who set a robot's desired power is the management plane's word, which no cluster reports.
func TestRobotAnnotationsStayTheManagementPlanes(t *testing.T) {
	set := `{"desired":"off","by":"alice"}`
	merged := mergeManagementAnnotations(
		map[string]string{"rlark.io/robot-power-set": set},
		map[string]string{"rlark.io/robot-power-set": "not the cluster's to say"},
	)
	if merged["rlark.io/robot-power-set"] != set {
		t.Fatalf("annotations = %v", merged)
	}
	// The cameras' calibration in force is written there and nowhere else: a report without it does not remove it.
	calibration := map[string]string{stations.CalibrationAnnotation: `{"id":"a"}`}
	if merged := mergeManagementAnnotations(calibration, map[string]string{}); merged[stations.CalibrationAnnotation] != `{"id":"a"}` {
		t.Fatalf("annotations = %v", merged)
	}
	// What a robot says of itself is carried up: its cameras' state (s1u-robot's video container).
	cameras := `{"state":"stuck","cameras":{"head":{"state":"stale","step":3}}}`
	if merged := mergeManagementAnnotations(map[string]string{"rlark.io/cameras": "{}"}, map[string]string{"rlark.io/cameras": cameras}); merged["rlark.io/cameras"] != cameras {
		t.Fatalf("annotations = %v", merged)
	}
	// The node's link record is Station API's on the management Node: a member Node's (an older s1u-robot tuner
	// wrote one) does not replace it, and the report does not remove it.
	record := `{"state":"up","since":1800000000,"restarts":0,"actions":[]}`
	merged = mergeManagementAnnotations(map[string]string{"rlark.io/link": record}, map[string]string{"rlark.io/link": `{"state":"down"}`})
	if merged["rlark.io/link"] != record {
		t.Fatalf("annotations = %v", merged)
	}
	if merged := mergeManagementAnnotations(map[string]string{"rlark.io/link": record}, map[string]string{}); merged["rlark.io/link"] != record {
		t.Fatalf("annotations = %v", merged)
	}
}

// Every category tag an administrator sets stays on the management Node, a tag added after this agent too.
func TestCategoryTagsStayTheManagementPlanes(t *testing.T) {
	tags := map[string]string{"rlark.io/node-category-edge": "true", "rlark.io/node-category-dev": "true"}
	merged := mergeManagementAnnotations(tags, map[string]string{"rlark.io/node-category-dev": "false"})
	if merged["rlark.io/node-category-edge"] != "true" || merged["rlark.io/node-category-dev"] != "true" {
		t.Fatalf("annotations = %v", merged)
	}
}
