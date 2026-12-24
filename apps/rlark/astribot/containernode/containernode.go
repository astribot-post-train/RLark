// Package containernode makes a machine that cannot run a kubelet (a cloud
// container without mounts, cgroups or namespaces of its own) a node of an
// RLark member cluster: it joins the site network and the cluster the way an
// admitted machine does, registers its Kubernetes Node, and runs the Pods bound
// to it as processes under proot, each container in a root of its own.
//
// Everything the node must keep across a replacement of the machine (its
// WireGuard key, kubelet credential, gateway program, system UUID, GPU
// assignment) lives in Config.StateDirectory on shared storage; the rest is
// local and rebuilt.
package containernode

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sync/errgroup"
	"sigs.k8s.io/yaml"
)

// Config is the node's one file, kept beside its state on shared storage.
type Config struct {
	NodeName  string `json:"nodeName"`
	ClusterID string `json:"clusterID"`
	// StateDirectory survives a replacement of the machine (shared storage).
	StateDirectory string `json:"stateDirectory"`
	// WorkDirectory is local disk: image cache, container roots, logs.
	WorkDirectory string `json:"workDirectory"`
	// MemoryDirectory holds emptyDir volumes of medium Memory (a tmpfs).
	MemoryDirectory string `json:"memoryDirectory"`
	// StationAPI is reached through the site tunnel, e.g. https://10.254.240.1:18443.
	StationAPI string `json:"stationAPI"`
	// AdmissionCode is an RLark node admission code, redeemed once; the answer
	// is kept in the state directory and the code is not needed again.
	AdmissionCode string `json:"admissionCode,omitempty"`
	// StationAPICAHash is "sha256:<hex>" of Station API's CA certificate (the
	// join command's check), fetched from /v1/bootstrap/ca.
	StationAPICAHash string `json:"stationAPICAHash"`
	KubeletPort      int    `json:"kubeletPort"`
	// KubeletVersion is reported in nodeInfo; the cluster's own version.
	KubeletVersion string `json:"kubeletVersion"`
	Proot          string `json:"proot"`
	// TunnelInterface is the site interface whose address is the node's
	// InternalIP (the only address the site's other members can reach).
	TunnelInterface string `json:"tunnelInterface"`
	RDMA            RDMA   `json:"rdma"`
	// StorageClasses maps a StorageClass name to the local directory that
	// holds the same data (a PV of that class is that directory).
	StorageClasses map[string]string `json:"storageClasses"`
	// Labels are node labels the node itself vouches for, e.g.
	// storage.rlark.io/<id>=true for the storage classes above.
	Labels map[string]string `json:"labels"`
	// Provided names the DaemonSets ("namespace/name") whose work the node
	// itself does (CNI, kube-proxy, device plugins, CSI node plugins): their
	// Pods are reported running and not started.
	Provided []string `json:"provided"`
	// RegistryCAs maps a registry host:port to the CA file of its certificate.
	RegistryCAs map[string]string `json:"registryCAs"`
	// Keepalive, when set, runs on every GPU no container holds, with {gpu}
	// replaced by its index: the host platform reclaims idle GPUs.
	Keepalive []string `json:"keepalive,omitempty"`
}

// RDMA is what the node advertises as rdma/hca and how its containers use it.
type RDMA struct {
	HCA int `json:"hca"`
	// Available is false where the HCAs cannot be opened: NCCL in containers
	// that ask for rdma/hca then uses sockets on SocketInterface.
	Available       bool   `json:"available"`
	SocketInterface string `json:"socketInterface"`
}

func LoadConfig(path string) (Config, error) {
	cfg := Config{KubeletPort: 10250, TunnelInterface: "st-wg0", Proot: "proot",
		MemoryDirectory: "/dev/shm/rcn", WorkDirectory: "/var/lib/rlark-container-node"}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if cfg.NodeName == "" || cfg.ClusterID == "" || cfg.StateDirectory == "" || cfg.StationAPI == "" || cfg.KubeletVersion == "" {
		return cfg, fmt.Errorf("%s: nodeName, clusterID, stateDirectory, stationAPI and kubeletVersion are required", path)
	}
	return cfg, nil
}

// localProot copies cfg.Proot to the work directory and returns the copy's
// path. The state directory where proot is built is 0700, and a container
// that runs as another user (station-agent runs as 65532) must exec proot.
func localProot(cfg Config) (string, error) {
	program, err := exec.LookPath(cfg.Proot)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(program)
	if err != nil {
		return "", err
	}
	// A new file in the old one's place: a proot still running keeps its own.
	local := filepath.Join(cfg.WorkDirectory, "proot")
	return local, replaceFile(local, data, 0o755)
}

// replaceFile writes path by a rename, so that a reader, or an agent started
// after a crash, finds the old file or the new one whole.
func replaceFile(path string, data []byte, mode os.FileMode) error {
	if err := os.WriteFile(path+".new", data, mode); err != nil {
		return err
	}
	// The umask or a leftover .new file can keep WriteFile's mode from applying.
	if err := os.Chmod(path+".new", mode); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// Run joins the machine and serves the node until ctx ends.
func Run(ctx context.Context, cfg Config) error {
	for _, dir := range []string{cfg.WorkDirectory, cfg.MemoryDirectory} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	proot, err := localProot(cfg)
	if err != nil {
		return err
	}
	cfg.Proot = proot
	m := &machine{cfg: cfg}
	if err := m.restore(); err != nil {
		return err
	}
	// Processes an earlier agent left behind (containers, GPU keepers, the
	// gateway) hold GPUs and the tunnel; their pods start them again.
	killLeftovers(ctx)
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error { return m.runTunnel(ctx) })
	// Joining runs in the group so that a failure also stops the tunnel.
	group.Go(func() error {
		address, err := m.tunnelAddress(ctx)
		if err != nil {
			return err
		}
		joined, err := m.join(ctx)
		if err != nil {
			return err
		}
		cluster, err := connect(ctx, cfg, joined)
		if err != nil {
			return err
		}
		gpus, err := newGPUs(cfg)
		if err != nil {
			return err
		}
		pods := newPods(cfg, cluster, address, gpus)
		group.Go(func() error { return runNode(ctx, cfg, cluster, address, joined, gpus) })
		group.Go(func() error { return pods.run(ctx) })
		group.Go(func() error { return pods.pruneImages(ctx) })
		group.Go(func() error { return serve(ctx, cfg, cluster, pods) })
		return gpus.keepalive(ctx)
	})
	return group.Wait()
}
