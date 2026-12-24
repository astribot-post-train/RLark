package containernode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"golang.org/x/sys/unix"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	coordinationv1ac "k8s.io/client-go/applyconfigurations/coordination/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	// fieldManager owns only what this node vouches for, so labels and
	// annotations other controllers put on the Node are never touched.
	fieldManager = "rlark-container-node"
	nodeInterval = 10 * time.Second
	// leaseDuration is the kubelet's default: four missed renewals.
	leaseDuration = 40
)

var (
	osPrettyName = regexp.MustCompile(`(?m)^PRETTY_NAME="?([^"\n]*)"?$`)
	prootVersion = regexp.MustCompile(`\d+\.\d+(\.\d+)?`)
)

// node reports the machine as a Kubernetes Node the way a kubelet does:
// registration, status every nodeInterval and the heartbeat Lease.
type node struct {
	cfg     Config
	client  kubernetes.Interface
	root    string // "/" outside tests: where cgroup and /proc files are read
	gpus    *gpus
	address string
	labels  map[string]string
	taints  []corev1.Taint
	info    *corev1ac.NodeSystemInfoApplyConfiguration
	uid     types.UID // empty until the Node is registered
	started metav1.Time

	diskPressure      bool
	diskPressureSince metav1.Time
}

func runNode(ctx context.Context, cfg Config, c *cluster, address string, joined nodeapi.AdmittedNode, g *gpus) error {
	n, err := newNode(cfg, c.client, "/", address, joined, g)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(nodeInterval)
	defer ticker.Stop()
	for {
		// The apiserver is reached through the tunnel and may be away for a
		// while; a hung call ends with the round, the next round retries and
		// the Lease outlasts a few misses.
		round, cancel := context.WithTimeout(ctx, nodeInterval)
		if err := n.report(round); err != nil {
			slog.Warn("report node", "node", cfg.NodeName, "err", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func newNode(cfg Config, client kubernetes.Interface, root, address string, joined nodeapi.AdmittedNode, g *gpus) (*node, error) {
	// Station API keys the node's record on systemUUID: a new one under the
	// same node name reads as another machine (Conflict), so it is made once
	// and kept with the rest of the node's state.
	uuidFile := filepath.Join(cfg.StateDirectory, "system-uuid")
	systemUUID, err := os.ReadFile(uuidFile)
	if errors.Is(err, fs.ErrNotExist) {
		systemUUID = []byte(uuid.NewString())
		err = os.WriteFile(uuidFile, systemUUID, 0o644)
	}
	if err != nil {
		return nil, err
	}
	out, err := exec.Command(cfg.Proot, "--version").CombinedOutput()
	version := prootVersion.Find(out)
	if version == nil {
		return nil, fmt.Errorf("%s --version: no version in %q: %v", cfg.Proot, out, err)
	}
	var uname unix.Utsname
	if err := unix.Uname(&uname); err != nil {
		return nil, err
	}
	osImage := ""
	osRelease, _ := os.ReadFile(filepath.Join(root, "etc/os-release"))
	if m := osPrettyName.FindSubmatch(osRelease); m != nil {
		osImage = string(m[1])
	}
	info := corev1ac.NodeSystemInfo().
		WithSystemUUID(string(systemUUID)).WithMachineID(string(systemUUID)).WithBootID(uuid.NewString()).
		WithKernelVersion(unix.ByteSliceToString(uname.Release[:])).WithOSImage(osImage).
		WithContainerRuntimeVersion("proot://" + string(version)).
		WithKubeletVersion(cfg.KubeletVersion).WithKubeProxyVersion(cfg.KubeletVersion).
		WithOperatingSystem(runtime.GOOS).WithArchitecture(runtime.GOARCH)

	labels := map[string]string{
		"kubernetes.io/hostname": cfg.NodeName,
		"kubernetes.io/arch":     runtime.GOARCH, "beta.kubernetes.io/arch": runtime.GOARCH,
		"kubernetes.io/os": runtime.GOOS, "beta.kubernetes.io/os": runtime.GOOS,
	}
	for _, pair := range strings.Split(joined.Labels, ",") {
		if key, value, ok := strings.Cut(pair, "="); ok {
			labels[key] = value
		}
	}
	// The label of every machine joined through the site tunnel: it brings the
	// station-agent-host DaemonSet, which keeps the tunnel's configuration and
	// gateway program current.
	labels["station.rlark.io/network"] = "host"
	// DaemonSets that work on the machine's host through nsenter (node-ssh-keys) stay off a container: it has none.
	labels["rlark.io/container-node"] = "true"
	maps.Copy(labels, cfg.Labels)

	var taints []corev1.Taint
	for _, taint := range strings.Split(joined.Taints, ",") {
		if taint == "" {
			continue
		}
		pair, effect, ok := strings.Cut(taint, ":")
		if !ok {
			return nil, fmt.Errorf("taint %q has no effect", taint)
		}
		key, value, _ := strings.Cut(pair, "=")
		taints = append(taints, corev1.Taint{Key: key, Value: value, Effect: corev1.TaintEffect(effect)})
	}
	now := metav1.Now()
	return &node{cfg: cfg, client: client, root: root, gpus: g, address: address, labels: labels, taints: taints,
		info: info, started: now, diskPressureSince: now}, nil
}

// report registers the Node when it is not (yet or any more), then renews
// its Lease and writes its status. The Lease goes first: a machine that
// cannot measure itself this round is still alive.
func (n *node) report(ctx context.Context) error {
	nodes := n.client.CoreV1().Nodes()
	apply := metav1.ApplyOptions{FieldManager: fieldManager, Force: true}
	if n.uid == "" {
		// Labels and taints are set only when the Node is created, as a
		// kubelet's --node-labels: others may change them later, such as
		// removing rlark.io/enabled to stop managing the node.
		created := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: n.cfg.NodeName, Labels: n.labels}, Spec: corev1.NodeSpec{Taints: n.taints}}
		registered, err := nodes.Create(ctx, created, metav1.CreateOptions{FieldManager: fieldManager})
		if apierrors.IsAlreadyExists(err) {
			registered, err = nodes.Get(ctx, n.cfg.NodeName, metav1.GetOptions{})
		}
		if err != nil {
			return err
		}
		n.uid = registered.UID
	}
	lease := coordinationv1ac.Lease(n.cfg.NodeName, corev1.NamespaceNodeLease).
		WithOwnerReferences(metav1ac.OwnerReference().WithAPIVersion("v1").WithKind("Node").
			WithName(n.cfg.NodeName).WithUID(n.uid)).
		WithSpec(coordinationv1ac.LeaseSpec().WithHolderIdentity(n.cfg.NodeName).
			WithLeaseDurationSeconds(leaseDuration).WithRenewTime(metav1.NowMicro()))
	if _, err := n.client.CoordinationV1().Leases(corev1.NamespaceNodeLease).Apply(ctx, lease, apply); err != nil {
		return err
	}

	var disk unix.Statfs_t
	if err := unix.Statfs(n.cfg.WorkDirectory, &disk); err != nil {
		return err
	}
	resources, err := capacity(n.root, n.cfg, n.gpus.count(), int64(disk.Blocks)*disk.Bsize)
	if err != nil {
		return err
	}
	// The kubelet's default hard eviction threshold: nodefs.available < 10%.
	pressure, pressureReason := corev1.ConditionFalse, "KubeletHasNoDiskPressure"
	if disk.Bavail*10 < disk.Blocks {
		pressure, pressureReason = corev1.ConditionTrue, "KubeletHasDiskPressure"
	}
	now := metav1.Now()
	if (pressure == corev1.ConditionTrue) != n.diskPressure {
		n.diskPressure, n.diskPressureSince = pressure == corev1.ConditionTrue, now
	}
	status := corev1ac.NodeStatus().
		WithCapacity(resources).WithAllocatable(resources).
		WithAddresses(
			corev1ac.NodeAddress().WithType(corev1.NodeInternalIP).WithAddress(n.address),
			corev1ac.NodeAddress().WithType(corev1.NodeHostName).WithAddress(n.cfg.NodeName)).
		WithDaemonEndpoints(corev1ac.NodeDaemonEndpoints().WithKubeletEndpoint(
			corev1ac.DaemonEndpoint().WithPort(int32(n.cfg.KubeletPort)))).
		WithNodeInfo(n.info)
	for _, c := range []struct {
		kind   corev1.NodeConditionType
		status corev1.ConditionStatus
		reason string
		since  metav1.Time
	}{
		{corev1.NodeReady, corev1.ConditionTrue, "KubeletReady", n.started},
		{corev1.NodeMemoryPressure, corev1.ConditionFalse, "KubeletHasSufficientMemory", n.started},
		{corev1.NodeDiskPressure, pressure, pressureReason, n.diskPressureSince},
		{corev1.NodePIDPressure, corev1.ConditionFalse, "KubeletHasSufficientPID", n.started},
		// Every Pod here uses the host's network: there is no Pod network to wait for.
		{corev1.NodeNetworkUnavailable, corev1.ConditionFalse, "HostNetwork", n.started},
	} {
		status.WithConditions(corev1ac.NodeCondition().WithType(c.kind).WithStatus(c.status).WithReason(c.reason).
			WithLastHeartbeatTime(now).WithLastTransitionTime(c.since))
	}
	_, err = nodes.ApplyStatus(ctx, corev1ac.Node(n.cfg.NodeName).WithStatus(status), apply)
	if apierrors.IsNotFound(err) {
		n.uid = "" // deleted, e.g. to admit the machine again: register anew
	}
	return err
}

// capacity is what the node offers. The host platform sizes the container
// below the machine through its cgroup, so its limits win over the machine's
// CPU count and memory where they are set.
func capacity(root string, cfg Config, gpuCount int, diskBytes int64) (corev1.ResourceList, error) {
	cpu := resource.NewQuantity(int64(runtime.NumCPU()), resource.DecimalSI)
	cpuMax, _ := os.ReadFile(filepath.Join(root, "sys/fs/cgroup/cpu.max"))
	if quota := strings.Fields(string(cpuMax)); len(quota) == 2 && quota[0] != "max" {
		limit, _ := strconv.ParseInt(quota[0], 10, 64)
		period, _ := strconv.ParseInt(quota[1], 10, 64)
		cpu = resource.NewMilliQuantity(limit*1000/period, resource.DecimalSI)
	}

	meminfo, err := os.ReadFile(filepath.Join(root, "proc/meminfo"))
	if err != nil {
		return nil, err
	}
	var memory int64
	for _, line := range strings.Split(string(meminfo), "\n") {
		if total, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			memory, err = strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(total), " kB"), 10, 64)
			memory *= 1024
		}
	}
	if err != nil {
		return nil, fmt.Errorf("MemTotal in %s/proc/meminfo: %w", root, err)
	}
	memoryMax, _ := os.ReadFile(filepath.Join(root, "sys/fs/cgroup/memory.max"))
	if limit, err := strconv.ParseInt(strings.TrimSpace(string(memoryMax)), 10, 64); err == nil && limit < memory {
		memory = limit
	}

	return corev1.ResourceList{
		corev1.ResourceCPU:              *cpu,
		corev1.ResourceMemory:           *resource.NewQuantity(memory, resource.BinarySI),
		corev1.ResourceEphemeralStorage: *resource.NewQuantity(diskBytes, resource.BinarySI),
		corev1.ResourcePods:             *resource.NewQuantity(110, resource.DecimalSI),
		"nvidia.com/gpu":                *resource.NewQuantity(int64(gpuCount), resource.DecimalSI),
		"rdma/hca":                      *resource.NewQuantity(int64(cfg.RDMA.HCA), resource.DecimalSI),
	}, nil
}
