package nodeagent

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHostRunSocket(t *testing.T) {
	for _, tt := range []struct {
		annotation, want string
	}{
		{"unix:///run/containerd-fleet/containerd.sock", "/host/run/containerd-fleet/containerd.sock"},
		{"unix:///run/containerd-robot/containerd.sock", "/host/run/containerd-robot/containerd.sock"},
		{"/run/containerd/containerd.sock", "/host/run/containerd/containerd.sock"},
		{"unix:///var/run/containerd/containerd.sock", "/host/run/containerd/containerd.sock"},
		{"unix:///opt/runtime/containerd.sock", ""},
		{"", ""},
	} {
		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "s1u-02-x86"}}
		if tt.annotation != "" {
			node.Annotations = map[string]string{CRISocketAnnotation: tt.annotation}
		}
		got, err := HostRunSocket(node)
		if got != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("HostRunSocket(%q) = %q, %v; want %q", tt.annotation, got, err, tt.want)
		}
	}
}
