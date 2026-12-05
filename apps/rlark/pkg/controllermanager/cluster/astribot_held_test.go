package cluster

import (
	"testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestRobotsHeldByTheirVendorsDoNotDegradeTheCluster(t *testing.T) {
	held := rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "s1u-314", Labels: map[string]string{"rlark.io/robot-holder": "vendor"}}}
	taken := *held.DeepCopy()
	taken.Status.KubernetesNodeUID = "uid"
	if kept := notHeld([]rlarkv1alpha1.Node{held, taken}); len(kept) != 1 || kept[0].Status.KubernetesNodeUID != "uid" {
		t.Fatalf("counted: %v", kept)
	}
}
