package containernode

import (
	"context"
	"os"
	"slices"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"
)

func TestEnvironment(t *testing.T) {
	member := &cluster{apiServer: "10.254.240.1:6443", client: fake.NewClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "jobs"}, Data: map[string][]byte{"password": []byte("pw")}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "settings", Namespace: "jobs"}, Data: map[string]string{"MODE": "fast", "PATH": "/opt/bin"}})}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "jobs", UID: testUID,
		Annotations: map[string]string{"rlark.io/management-task-name": "task-1"}}}
	c := &corev1.Container{
		EnvFrom: []corev1.EnvFromSource{
			{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "settings"}}},
			{Prefix: "X_", SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "absent"}, Optional: ptr.To(true)}},
		},
		Env: []corev1.EnvVar{
			{Name: "FLEET_NODE_IP_ADDRESS", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "status.hostIP"}}},
			{Name: "TASK", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.annotations['rlark.io/management-task-name']"}}},
			{Name: "PASSWORD", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "db"}, Key: "password"}}},
			{Name: "UNSET", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "db"}, Key: "nope", Optional: ptr.To(true)}}},
			{Name: "URL", Value: "http://$(FLEET_NODE_IP_ADDRESS):$(PORT)/$(MODE)/$$(MODE)"},
		},
	}
	img := image{Config: ocispec.ImageConfig{Env: []string{"PATH=/usr/bin", "LANG=C.UTF-8"}}}
	env, scope, err := environment(context.Background(), member, pod, c, img, "10.254.240.7")
	if err != nil {
		t.Fatal(err)
	}
	hostname, _ := os.Hostname()
	want := []string{"PATH=/opt/bin", "LANG=C.UTF-8", "HOSTNAME=" + hostname,
		"KUBERNETES_SERVICE_HOST=10.254.240.1", "KUBERNETES_SERVICE_PORT=6443", "MODE=fast",
		"FLEET_NODE_IP_ADDRESS=10.254.240.7", "TASK=task-1", "PASSWORD=pw", "URL=http://10.254.240.7:$(PORT)/fast/$(MODE)"}
	if !slices.Equal(env, want) {
		t.Fatalf("env\n got %q\nwant %q", env, want)
	}
	if scope["MODE"] != "fast" || scope["PATH"] != "/opt/bin" || scope["HOSTNAME"] != "" {
		t.Fatalf("expansion scope %v", scope)
	}

	c.Env = []corev1.EnvVar{{Name: "P", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "db"}, Key: "nope"}}}}
	if _, _, err := environment(context.Background(), member, pod, c, img, ""); err == nil {
		t.Fatal("a missing required key did not fail")
	}
}

func TestExpand(t *testing.T) {
	env := map[string]string{"A": "1", "B": ""}
	for in, want := range map[string]string{
		"$(A)-$(B)-$(C)": "1--$(C)",
		"$$(A)":          "$(A)",
		"$A $":           "$A $",
		"x$(A":           "x$(A",
		"$$$(A)":         "$1",
	} {
		if got := expand(in, env); got != want {
			t.Errorf("expand(%q) = %q, want %q", in, got, want)
		}
	}
}
