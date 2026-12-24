package containernode

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// testNode is a node on a fake cluster, with a fake proot and machine files
// under a temporary root.
func testNode(t *testing.T, files map[string]string) (*node, *fake.Clientset) {
	t.Helper()
	root, state := t.TempDir(), t.TempDir()
	files["usr/bin/proot"] = "#!/bin/sh\necho 'proot 5.1.0'\n"
	files["etc/os-release"] = "NAME=\"Ubuntu\"\nPRETTY_NAME=\"Ubuntu 22.04.3 LTS\"\n"
	files["proc/meminfo"] = "MemTotal:       16384 kB\nMemFree:        1024 kB\n"
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{NodeName: "dev-1", StateDirectory: state, WorkDirectory: root, KubeletPort: 10250,
		KubeletVersion: "v1.36.6", Proot: filepath.Join(root, "usr/bin/proot"), RDMA: RDMA{HCA: 8},
		Labels: map[string]string{"storage.rlark.io/sc-1": "true"}}
	joined := nodeapi.AdmittedNode{Labels: "rlark.io/enabled=true,rlark.io/cluster-id=gpu", Taints: "dedicated=gpu:NoSchedule,maintenance:NoExecute"}
	client := fake.NewClientset()
	// The apiserver gives every object a UID; the fake does not.
	client.PrependReactor("create", "nodes", func(action clienttesting.Action) (bool, runtime.Object, error) {
		action.(clienttesting.CreateAction).GetObject().(*corev1.Node).UID = uuid.NewUUID()
		return false, nil, nil
	})
	n, err := newNode(cfg, client, root, "10.254.240.9", joined, testGPUs(t, Config{}, 2))
	if err != nil {
		t.Fatal(err)
	}
	return n, client
}

func TestNodeRegistersReportsAndRenews(t *testing.T) {
	n, client := testNode(t, map[string]string{
		"sys/fs/cgroup/cpu.max":    "1600000 100000\n",
		"sys/fs/cgroup/memory.max": "8192\n",
	})
	ctx := context.Background()
	if err := n.report(ctx); err != nil {
		t.Fatal(err)
	}
	node, err := client.CoreV1().Nodes().Get(ctx, "dev-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The fake clientset's status apply drops metadata and spec, which the
	// apiserver keeps: labels and taints are read from what was created.
	var created corev1.Node
	for _, action := range client.Actions() {
		if action, ok := action.(clienttesting.CreateAction); ok && action.GetResource().Resource == "nodes" {
			created = *action.GetObject().(*corev1.Node)
		}
		if action, ok := action.(clienttesting.PatchAction); ok && action.GetResource().Resource == "nodes" && action.GetSubresource() == "" {
			t.Errorf("node metadata or spec written after creation: %s", action.GetPatch())
		}
	}
	for key, value := range map[string]string{
		"kubernetes.io/hostname": "dev-1", "rlark.io/enabled": "true", "rlark.io/cluster-id": "gpu",
		"station.rlark.io/network": "host", "rlark.io/container-node": "true", "storage.rlark.io/sc-1": "true",
	} {
		if created.Labels[key] != value {
			t.Errorf("label %s = %q, want %q", key, created.Labels[key], value)
		}
	}
	wantTaints := []corev1.Taint{{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoSchedule}, {Key: "maintenance", Effect: corev1.TaintEffectNoExecute}}
	if len(created.Spec.Taints) != 2 || created.Spec.Taints[0] != wantTaints[0] || created.Spec.Taints[1] != wantTaints[1] {
		t.Errorf("taints = %v", created.Spec.Taints)
	}
	capacity := node.Status.Capacity
	for name, want := range map[corev1.ResourceName]string{"cpu": "16", "memory": "8Ki", "nvidia.com/gpu": "2", "rdma/hca": "8", "pods": "110"} {
		if got := capacity[name]; got.Cmp(resource.MustParse(want)) != 0 {
			t.Errorf("capacity %s = %s, want %s", name, got.String(), want)
		}
	}
	if node.Status.Addresses[0] != (corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: "10.254.240.9"}) {
		t.Errorf("addresses = %v", node.Status.Addresses)
	}
	info := node.Status.NodeInfo
	if info.ContainerRuntimeVersion != "proot://5.1.0" || info.OSImage != "Ubuntu 22.04.3 LTS" || info.KubeletVersion != "v1.36.6" || info.SystemUUID == "" {
		t.Errorf("nodeInfo = %+v", info)
	}
	if node.Status.DaemonEndpoints.KubeletEndpoint.Port != 10250 {
		t.Errorf("kubelet port = %d", node.Status.DaemonEndpoints.KubeletEndpoint.Port)
	}
	ready := false
	for _, condition := range node.Status.Conditions {
		ready = ready || condition.Type == corev1.NodeReady && condition.Status == corev1.ConditionTrue
	}
	if !ready {
		t.Errorf("conditions = %v", node.Status.Conditions)
	}
	lease, err := client.CoordinationV1().Leases(corev1.NamespaceNodeLease).Get(ctx, "dev-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if *lease.Spec.HolderIdentity != "dev-1" || *lease.Spec.LeaseDurationSeconds != 40 || lease.OwnerReferences[0].UID != node.UID || node.UID == "" {
		t.Errorf("lease = %+v", lease)
	}

}

func TestNodeRegistersAgainAfterDeletion(t *testing.T) {
	n, client := testNode(t, map[string]string{})
	ctx := context.Background()
	if err := n.report(ctx); err != nil {
		t.Fatal(err)
	}
	if err := client.CoreV1().Nodes().Delete(ctx, "dev-1", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	// The apiserver does not create a Node from a status apply; the fake would.
	client.PrependReactor("patch", "nodes", func(action clienttesting.Action) (bool, runtime.Object, error) {
		_, err := client.Tracker().Get(action.GetResource(), "", "dev-1")
		return action.GetSubresource() == "status" && err != nil, nil, err
	})
	if err := n.report(ctx); err == nil {
		t.Fatal("status of a deleted Node reported")
	}
	if err := n.report(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CoreV1().Nodes().Get(ctx, "dev-1", metav1.GetOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestRestartLeavesTheLabelsOthersChanged(t *testing.T) {
	n, client := testNode(t, map[string]string{})
	ctx := context.Background()
	if err := n.report(ctx); err != nil {
		t.Fatal(err)
	}
	// Unmanaging the node removes rlark.io/enabled; a restarted agent must not
	// put it back.
	node, _ := client.CoreV1().Nodes().Get(ctx, "dev-1", metav1.GetOptions{})
	delete(node.Labels, "rlark.io/enabled")
	if _, err := client.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	n.uid = ""
	if err := n.report(ctx); err != nil {
		t.Fatal(err)
	}
	node, _ = client.CoreV1().Nodes().Get(ctx, "dev-1", metav1.GetOptions{})
	if _, ok := node.Labels["rlark.io/enabled"]; ok || n.uid != node.UID {
		t.Fatalf("labels %v, uid %s of %s", node.Labels, n.uid, node.UID)
	}
}

func TestSystemUUIDIsKeptAcrossRestarts(t *testing.T) {
	first, _ := testNode(t, map[string]string{})
	uuidFile := filepath.Join(first.cfg.StateDirectory, "system-uuid")
	again, err := newNode(first.cfg, fake.NewClientset(), first.root, "10.254.240.9", nodeapi.AdmittedNode{}, first.gpus)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(uuidFile)
	if *again.info.SystemUUID != string(saved) || *first.info.SystemUUID != string(saved) {
		t.Fatalf("system UUIDs %s, %s, saved %s", *first.info.SystemUUID, *again.info.SystemUUID, saved)
	}
	if *again.info.BootID == *first.info.BootID {
		t.Fatal("boot ID kept across restarts")
	}
}

func TestCapacityWithoutCgroupLimits(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "proc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "proc/meminfo"), []byte("MemTotal:       2048 kB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sys/fs/cgroup"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "sys/fs/cgroup/cpu.max"), []byte("max 100000\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "sys/fs/cgroup/memory.max"), []byte("max\n"), 0o644)
	resources, err := capacity(root, Config{}, 0, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if memory := resources[corev1.ResourceMemory]; memory.Value() != 2048*1024 {
		t.Errorf("memory = %s", memory.String())
	}
	if cpu := resources[corev1.ResourceCPU]; cpu.Sign() <= 0 {
		t.Errorf("cpu = %s", cpu.String())
	}
}
