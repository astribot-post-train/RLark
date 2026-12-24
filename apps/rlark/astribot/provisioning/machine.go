package provisioning

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/sshlogin"
)

// Machine is a logged-in session on the first machine.
type Machine interface {
	// Run runs a script of RLark's own as root. stdin, when not nil, is what the script reads; each line it
	// prints goes to line, when not nil. It answers what the script printed; a script that fails answers an error
	// that carries its last lines.
	Run(ctx context.Context, script string, stdin io.Reader, line func(string)) (string, error)
	Close() error
}

const (
	// BootstrapDir is where the installer is unpacked on the machine, as Station API's join puts it.
	BootstrapDir = "/var/lib/rlark/bootstrap"
	// DiskFloor is the free space /var/lib needs: the installer, the images of the control plane and of
	// RLark's components.
	DiskFloor = 50 << 30
	// CacheVolume is the site cache's volume, made when the machine has room for it beside the floor.
	CacheVolume         = "site-cache=300G:/var/lib/rlark/site-cache"
	provisionCacheFloor = 300<<30 + DiskFloor
	// TunnelPort is the WireGuard port of a site's hub that has an address of its own.
	TunnelPort = 51820
)

// requirements are what a machine that becomes a node of a site must have, by the key the precheck prints for it.
var requirements = map[string]string{
	"systemd": "systemd", "tar": "tar", "wireguard": "the wireguard kernel module", "curl": "curl (apt-get could not install it)",
}

// ReadMachine reads what a machine that becomes a node of a site needs, and refuses one that lacks it: systemd, tar,
// curl, the wireguard module, an address of its own network, floor bytes free in /var/lib. It reads too the sha256 of the
// installer the machine holds and its tunnel key, when it has them.
func ReadMachine(ctx context.Context, machine Machine, floor int64) (rlarkv1alpha1.ClusterProvisionFacts, string, error) {
	out, err := machine.Run(ctx, sshlogin.Assign("bootstrap", BootstrapDir)+precheckScript, nil, nil)
	if err != nil {
		return rlarkv1alpha1.ClusterProvisionFacts{}, "", err
	}
	seen := OutputValues(out)
	free, _ := strconv.ParseInt(seen["diskfree"], 10, 64)
	facts := machineFacts(out, seen, free)
	gpus := DescribeGPUs(facts.GPUs)
	if fault := seen["gpufault"]; fault != "" {
		gpus += " (" + fault + ")"
	}
	readback := fmt.Sprintf("%s, %s, kernel %s; %s; /var/lib %s free; private address %s",
		facts.NodeName, facts.OS, facts.Kernel, gpus, facts.DiskFree, facts.PrivateAddress)
	var missing []string
	for key, what := range requirements {
		if _, found := seen[key]; !found {
			missing = append(missing, what)
		}
	}
	slices.Sort(missing)
	switch {
	case len(missing) > 0:
		return facts, readback, fmt.Errorf("the machine has no %s", strings.Join(missing, ", "))
	case facts.PrivateAddress == "":
		return facts, readback, errors.New("the machine has no default route, so no address of its own network")
	case free < floor:
		return facts, readback, fmt.Errorf("/var/lib has %s free; the installer and the images need %d GiB", facts.DiskFree, floor>>30)
	}
	return facts, readback, nil
}

// machineFacts are the facts in the precheck's output: values holds its last line of each key; gpu and route have a
// line for each GPU and network.
func machineFacts(out string, values map[string]string, free int64) rlarkv1alpha1.ClusterProvisionFacts {
	facts := rlarkv1alpha1.ClusterProvisionFacts{
		NodeName: values["hostname"], CacheVolume: free >= provisionCacheFloor,
		MachineFacts: rlarkv1alpha1.MachineFacts{
			OS: values["os"], Kernel: values["kernel"], PrivateAddress: values["address"],
			BundleSHA256: values["bundle"], PublicKey: values["publickey"], DiskFree: fmt.Sprintf("%d GiB", free>>30),
		},
	}
	var models []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if model, ok := strings.CutPrefix(line, "gpu="); ok {
			models = append(models, model)
		}
		if route, ok := strings.CutPrefix(line, "route="); ok {
			if prefix, err := netip.ParsePrefix(route); err == nil && prefix.Addr().Is4() && !prefix.Addr().IsLoopback() {
				facts.Routes = append(facts.Routes, prefix.Masked().String())
			}
		}
	}
	facts.GPUs = CountGPUs(models)
	slices.Sort(facts.Routes)
	facts.Routes = slices.Compact(facts.Routes)
	return facts
}

// CountGPUs counts the GPUs of each model, from a machine's list with a model for each GPU.
func CountGPUs(models []string) []rlarkv1alpha1.ClusterProvisionGPU {
	count := map[string]int32{}
	for _, model := range models {
		if model = strings.TrimSpace(model); model != "" {
			count[model]++
		}
	}
	var gpus []rlarkv1alpha1.ClusterProvisionGPU
	for _, model := range slices.Sorted(maps.Keys(count)) {
		gpus = append(gpus, rlarkv1alpha1.ClusterProvisionGPU{Model: model, Count: count[model]})
	}
	return gpus
}

func DescribeGPUs(gpus []rlarkv1alpha1.ClusterProvisionGPU) string {
	if len(gpus) == 0 {
		return "no NVIDIA GPU"
	}
	parts := make([]string, 0, len(gpus))
	for _, gpu := range gpus {
		parts = append(parts, fmt.Sprintf("%d × %s", gpu.Count, gpu.Model))
	}
	return strings.Join(parts, ", ")
}
