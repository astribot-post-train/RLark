package provisioning

import (
	_ "embed"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
)

var (
	//go:embed scripts/precheck.sh
	precheckScript string
	//go:embed scripts/unpack-installer.sh
	unpackInstallerScript string
	//go:embed scripts/tunnel-key.sh
	tunnelKeyScript string
	//go:embed scripts/control-plane.sh
	controlPlaneScript string
	//go:embed scripts/login-key.sh
	loginKeyFunctions string
)

// Assign sets shell variables, on one line, for a script that follows: names and values in turn.
func Assign(pairs ...string) string {
	var out []string
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, pairs[i]+"="+nodessh.Quote(pairs[i+1]))
	}
	return strings.Join(out, " ") + "\n"
}

// unpackInstaller takes the installer of sha256 expect from stdin, then makes the machine's tunnel key.
func unpackInstaller(registry, expect string) string {
	return Assign("bootstrap", BootstrapDir, "expect", expect) + unpackInstallerScript + makeTunnelKey(registry)
}

// makeTunnelKey makes the tunnel key of a machine that holds the installer, and prints the CA of registry.
func makeTunnelKey(registry string) string {
	return Assign("bootstrap", BootstrapDir, "registry", registry) + tunnelKeyScript
}

// ControlPlaneScript makes the machine the cluster's control plane, from the node's tunnel document (stdin).
func ControlPlaneScript(facts rlarkv1alpha1.ClusterProvisionFacts) string {
	settings := []string{"CONTROL_PLANE_NAME", facts.ControlPlaneName, "POD_SUBNET", facts.PodSubnet, "SERVICE_SUBNET", facts.ServiceSubnet,
		// WORKLOADS: the first machine is the cluster's control plane and its worker too (its GPUs run the site's Jobs).
		"NODE_NAME", facts.NodeName, "WORKLOADS", "yes"}
	if facts.CacheVolume {
		settings = append(settings, "NODE_VOLUMES", CacheVolume)
	}
	return Assign("bootstrap", BootstrapDir) + "export " + Assign(settings...) + controlPlaneScript
}

// OutputValues reads the key=value lines a script printed.
func OutputValues(out string) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			values[key] = value
		}
	}
	return values
}

// LastLine is the last line of out that holds want, or its last line.
func LastLine(out, want string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], want) {
			return strings.TrimSpace(lines[i])
		}
	}
	return strings.TrimSpace(lines[len(lines)-1])
}
