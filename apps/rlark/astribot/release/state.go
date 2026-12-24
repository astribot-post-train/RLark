package release

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/types"
)

// State is what an environment runs, in the terms a release states it. The command reads it from the site, derives
// it from an environment and its release (Desired), and records it before it changes anything, so that the record is
// what a run is taken back to.
type State struct {
	// ControlPlane is compose service -> image.
	ControlPlane map[string]string `json:"controlPlane"`
	// Compose is the control plane's compose file and the site's values of it. Stated by a run with a tree (the
	// tree's file, the environment's values) and by a state recorded before a run; none stated leaves them as
	// they are.
	Compose *ComposeFile `json:"compose,omitempty"`
	// ControlPlaneConfig is compose service -> the hash of its definition (docker compose config --hash): its
	// running container's (read), or what the stated file, values and image make of it.
	ControlPlaneConfig map[string]string       `json:"controlPlaneConfig,omitempty"`
	StockExecutor      string                  `json:"stockExecutor,omitempty"`
	Clusters           map[string]ClusterState `json:"clusters"`
	// AddonsAfter is Addon -> the Addons it is written after.
	AddonsAfter map[string][]string `json:"addonsAfter,omitempty"`
	// Record is the record of the release the site runs (CurrentRelease), written when a run is done; none is
	// stated by a run without a tree, which leaves it as it is.
	Record map[string]string `json:"record,omitempty"`
}

// ComposeFile is the control plane's compose file and its env file but the services' images.
type ComposeFile struct {
	File      string            `json:"file"`
	Variables map[string]string `json:"variables"`
}

type ClusterState struct {
	// clusterUID is the Cluster the state was read of, which a node agent image change is bound to.
	clusterUID types.UID
	// agentShape is the agent's memory limit and metrics address as read; every release states agentShape.
	agentShape string
	Agent      string `json:"agent"`
	// AgentDeployment is the name of the cluster agent's Deployment, as the site has it (read, not stated).
	AgentDeployment  string `json:"agentDeployment,omitempty"`
	Tools            string `json:"tools"`
	NodeAgent        string `json:"nodeAgent"`
	StationAgent     string `json:"stationAgent"`
	StationWireguard string `json:"stationWireguard"`
	// GatewayProgram is the image of the host's gateway program (station-agent-host), StationWireguard's unless the
	// environment states the cluster's own.
	GatewayProgram string `json:"gatewayProgram"`
	// StationPullSecret is the account every Station DaemonSet of the cluster pulls with (the environment's
	// station.pullSecret), read as the imagePullSecrets each has while they agree. One not stated is not compared.
	StationPullSecret string                `json:"stationPullSecret,omitempty"`
	Addons            map[string]AddonState `json:"addons"`
}

// Change is one thing a stage changes: what, from what, to what.
type Change struct {
	Stage string
	What  string
	From  string
	To    string
	// DeferredReason is why the run leaves the change for a later one; empty for a change it makes.
	DeferredReason string
}

// splitDeferred are the changes a run makes and those it leaves for a later one.
func splitDeferred(changes []Change) (pending, deferred []Change) {
	for _, change := range changes {
		if change.DeferredReason == "" {
			pending = append(pending, change)
		} else {
			deferred = append(deferred, change)
		}
	}
	return pending, deferred
}

func (c Change) String() string {
	if c.DeferredReason != "" {
		return fmt.Sprintf("%-16s %s: deferred (%s)", c.Stage, c.What, c.DeferredReason)
	}
	return fmt.Sprintf("%-16s %s: %s -> %s", c.Stage, c.What, short(c.From), short(c.To))
}

// short keeps a digest readable in a line: the repository and 12 hex digits.
func short(value string) string {
	if at := len(value) - 64; at > 8 && value[at-7:at] == "sha256:" {
		return value[:at+12]
	}
	if len(value) > 120 {
		return value[:117] + "..."
	}
	if value == "" {
		return "(none)"
	}
	return value
}

// samePlaneImage: two references are one image of the control plane's machine when they name the same digest, whichever
// registry the machine pulls it from (environment controlPlane.images); without digests, when they are equal. It is not
// for a member cluster's image: a node pulls by the name, so another name for the same digest is a change there.
func samePlaneImage(a, b string) bool {
	_, da, digestA := strings.Cut(a, "@sha256:")
	_, db, digestB := strings.Cut(b, "@sha256:")
	if digestA && digestB {
		return da == db
	}
	return a == b
}

func changed(stage, what, from, to string, into *[]Change) {
	if from != to {
		*into = append(*into, Change{Stage: stage, What: what, From: from, To: to})
	}
}
