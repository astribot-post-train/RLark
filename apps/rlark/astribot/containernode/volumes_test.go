package containernode

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
)

func testVolumes(t *testing.T, objects ...runtime.Object) (*volumes, *fake.Clientset, *int) {
	client := fake.NewSimpleClientset(objects...)
	tokens := new(int)
	client.PrependReactor("create", "serviceaccounts", func(action clienttesting.Action) (bool, runtime.Object, error) {
		request := action.(clienttesting.CreateAction).GetObject().(*authenticationv1.TokenRequest)
		*tokens++
		request.Status = authenticationv1.TokenRequestStatus{
			Token:               request.Spec.Audiences[0] + "-" + string(rune('0'+*tokens)),
			ExpirationTimestamp: metav1.NewTime(time.Now().Add(time.Duration(*request.Spec.ExpirationSeconds) * time.Second)),
		}
		return true, request, nil
	})
	cfg := Config{WorkDirectory: t.TempDir(), MemoryDirectory: t.TempDir(),
		StorageClasses: map[string]string{"kpfs": "/kpfs-regular"}}
	return newVolumes(cfg, &cluster{client: client, apiServer: "10.254.240.1:6443"}), client, tokens
}

func read(t *testing.T, path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMountRendersSecretConfigMapAndProjectedVolumes(t *testing.T) {
	v, client, tokens := testVolumes(t,
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ssh", Namespace: "jobs"}, Data: map[string][]byte{"authorized_key": []byte("key"), "other": []byte("x")}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "supervisor", Namespace: "jobs"}, Data: map[string]string{"supervisor.json": "{}"}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "kube-root-ca.crt", Namespace: "jobs"}, Data: map[string]string{"ca.crt": "CA"}})
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "jobs", UID: "uid", Labels: map[string]string{"b": "2", "a": "1"}},
		Spec: corev1.PodSpec{ServiceAccountName: "default", Volumes: []corev1.Volume{
			{Name: "ssh", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "ssh", DefaultMode: ptr.To[int32](0o600),
				Items: []corev1.KeyToPath{{Key: "authorized_key", Path: "keys/authorized_key"}}}}},
			{Name: "processes", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "supervisor"}}}},
			{Name: "missing", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "absent"}, Optional: ptr.To(true)}}},
			{Name: "api", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
				{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Audience: "station.rlark.io", ExpirationSeconds: ptr.To[int64](600), Path: "token"}},
				{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "kube-root-ca.crt"}}},
				{DownwardAPI: &corev1.DownwardAPIProjection{Items: []corev1.DownwardAPIVolumeFile{
					{Path: "namespace", FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.namespace"}},
					{Path: "labels", FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.labels"}}}}},
			}}}},
		}},
	}
	paths, err := v.mount(context.Background(), pod)
	if err != nil {
		t.Fatal(err)
	}
	volumes := filepath.Join(v.cfg.WorkDirectory, "pods", "uid", "volumes")
	if paths["ssh"] != filepath.Join(volumes, "ssh") || paths["api"] != filepath.Join(volumes, "api") {
		t.Fatalf("paths %v", paths)
	}
	if read(t, filepath.Join(paths["ssh"], "keys/authorized_key")) != "key" {
		t.Fatal("secret item not written")
	}
	if info, _ := os.Stat(filepath.Join(paths["ssh"], "keys/authorized_key")); info.Mode().Perm() != 0o600 {
		t.Fatalf("secret mode %v", info.Mode())
	}
	if _, err := os.Stat(filepath.Join(paths["ssh"], "other")); !os.IsNotExist(err) {
		t.Fatal("a key outside items was written")
	}
	if entries, _ := os.ReadDir(paths["missing"]); len(entries) != 2 { // only ..data and its empty version
		t.Fatalf("optional missing ConfigMap: %v", entries)
	}
	for name, want := range map[string]string{"token": "station.rlark.io-1", "ca.crt": "CA", "namespace": "jobs", "labels": "a=\"1\"\nb=\"2\"\n"} {
		if got := read(t, filepath.Join(paths["api"], name)); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}

	// The supervisor ConfigMap changes in place; the token is reused until 80%
	// of its lifetime has passed.
	cm, _ := client.CoreV1().ConfigMaps("jobs").Get(context.Background(), "supervisor", metav1.GetOptions{})
	cm.Data["supervisor.json"] = `{"v":2}`
	client.CoreV1().ConfigMaps("jobs").Update(context.Background(), cm, metav1.UpdateOptions{})
	if err := v.refresh(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(paths["processes"], "supervisor.json")) != `{"v":2}` || *tokens != 1 {
		t.Fatalf("after refresh: tokens requested %d", *tokens)
	}
	if entries, _ := os.ReadDir(paths["processes"]); len(entries) != 3 { // ..data, one version, supervisor.json
		t.Fatalf("old versions left: %v", entries)
	}
	key := "uid/api/token"
	v.tokens[key] = token{v.tokens[key].value, time.Now().Add(-time.Second)}
	if err := v.refresh(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(paths["api"], "token")) != "station.rlark.io-2" {
		t.Fatal("token not renewed")
	}

	if err := v.remove("uid"); err != nil {
		t.Fatal(err)
	}
	// The pod's own directory, volumes included, is its worker's to remove.
	if _, err := os.Stat(filepath.Join(v.cfg.MemoryDirectory, "uid")); !os.IsNotExist(err) || len(v.tokens) != 0 {
		t.Fatal("remove left memory volumes or tokens")
	}
}

func TestMountMissingConfigMapFails(t *testing.T) {
	v, _, _ := testVolumes(t)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "jobs", UID: "uid"}, Spec: corev1.PodSpec{Volumes: []corev1.Volume{
		{Name: "c", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "absent"}}}}}}}
	if _, err := v.mount(context.Background(), pod); err == nil {
		t.Fatal("mount of a missing ConfigMap succeeded")
	}
}

func TestMountDirectoriesAndClaims(t *testing.T) {
	host := t.TempDir()
	bound := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "p-data", Namespace: "jobs"},
		Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "pv-1"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
	pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv-1"}, Spec: corev1.PersistentVolumeSpec{StorageClassName: "kpfs"}}
	v, client, _ := testVolumes(t, bound, pv)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "jobs", UID: "uid"}, Spec: corev1.PodSpec{Volumes: []corev1.Volume{
		{Name: "shm", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory}}},
		{Name: "tools", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		{Name: "build", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: filepath.Join(host, "build"), Type: ptr.To(corev1.HostPathDirectoryOrCreate)}}},
		{Name: "lock", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: filepath.Join(host, "run/lock"), Type: ptr.To(corev1.HostPathFileOrCreate)}}},
		{Name: "kubelet", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: filepath.Join(host, "var/lib/kubelet")}}},
		{Name: "data", VolumeSource: corev1.VolumeSource{Ephemeral: &corev1.EphemeralVolumeSource{}}},
	}}}
	paths, err := v.mount(context.Background(), pod)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"shm":     filepath.Join(v.cfg.MemoryDirectory, "uid", "shm"),
		"tools":   filepath.Join(v.cfg.WorkDirectory, "pods", "uid", "volumes", "tools"),
		"build":   filepath.Join(host, "build"),
		"lock":    filepath.Join(host, "run/lock"),
		"kubelet": filepath.Join(host, "var/lib/kubelet"),
		"data":    "/kpfs-regular",
	}
	for name, path := range want {
		if paths[name] != path {
			t.Fatalf("%s -> %s, want %s", name, paths[name], path)
		}
	}
	if info, err := os.Stat(paths["tools"]); err != nil || info.Mode().Perm() != 0o777 {
		t.Fatalf("emptyDir %v, %v", info, err)
	}
	if info, err := os.Stat(paths["lock"]); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("FileOrCreate %v, %v", info, err)
	}
	if info, err := os.Stat(paths["kubelet"]); err != nil || !info.IsDir() {
		t.Fatalf("missing untyped hostPath %v, %v", info, err)
	}

	sub, err := mountSource(paths, corev1.VolumeMount{Name: "tools", SubPath: "a/b"})
	if info, statErr := os.Stat(sub); err != nil || statErr != nil || !info.IsDir() {
		t.Fatalf("subPath %s: %v %v", sub, err, statErr)
	}

	bound.Status.Phase = corev1.ClaimPending
	client.CoreV1().PersistentVolumeClaims("jobs").UpdateStatus(context.Background(), bound, metav1.UpdateOptions{})
	if _, err := v.mount(context.Background(), pod); err == nil {
		t.Fatal("mount of an unbound claim succeeded")
	}
	pv.Spec.StorageClassName = "rclone"
	bound.Status.Phase = corev1.ClaimBound
	client.CoreV1().PersistentVolumeClaims("jobs").UpdateStatus(context.Background(), bound, metav1.UpdateOptions{})
	client.CoreV1().PersistentVolumes().Update(context.Background(), pv, metav1.UpdateOptions{})
	if _, err := v.mount(context.Background(), pod); err == nil {
		t.Fatal("mount of an unmapped storage class succeeded")
	}
}

func TestRefreshGoesOnPastAVolumeWhoseSourceIsGone(t *testing.T) {
	v, client, _ := testVolumes(t,
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "gone", Namespace: "jobs"}, Data: map[string][]byte{"key": []byte("x")}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "settings", Namespace: "jobs"}, Data: map[string]string{"mode": "slow"}})
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "jobs", UID: "uid"}, Spec: corev1.PodSpec{Volumes: []corev1.Volume{
		{Name: "gone", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "gone"}}},
		{Name: "settings", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "settings"}}}},
	}}}
	ctx := context.Background()
	paths, err := v.mount(ctx, pod)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.CoreV1().Secrets("jobs").Delete(ctx, "gone", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CoreV1().ConfigMaps("jobs").Update(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "settings", Namespace: "jobs"},
		Data: map[string]string{"mode": "fast"}}, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := v.refresh(ctx, pod); err == nil {
		t.Fatal("the missing Secret is not reported")
	}
	if data, err := os.ReadFile(filepath.Join(paths["settings"], "mode")); err != nil || string(data) != "fast" {
		t.Fatalf("the volume after it: %q, %v", data, err)
	}
}

func TestEnvironment(t *testing.T) {
	v, _, _ := testVolumes(t,
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "jobs"}, Data: map[string][]byte{"password": []byte("pw")}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "settings", Namespace: "jobs"}, Data: map[string]string{"MODE": "fast", "PATH": "/opt/bin"}})
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "jobs", UID: "uid",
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
	env, scope, err := v.environment(context.Background(), pod, c, img, "10.254.240.7")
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
	if _, _, err := v.environment(context.Background(), pod, c, img, ""); err == nil {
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
