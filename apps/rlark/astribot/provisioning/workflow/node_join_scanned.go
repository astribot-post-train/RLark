package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/google/uuid"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// A join may name a Machine that discovery scanned: it is logged in to as it was scanned, and while the join is there
// the Machine carries its admission, claimed by the join.
const (
	nodeJoinMachineClaim = "station.rlark.io/ssh-join-machine-claim"
	nodeJoinMachineUID   = "station.rlark.io/ssh-join-machine-uid"
)

// readMachine reads the Machine discovery recorded.
func (g *Service) readMachine(ctx context.Context, name string) (*stationv1alpha1.Machine, error) {
	machine, err := typedobject.Get[stationv1alpha1.Machine](ctx, g.machines(), name)
	return &machine, err
}

// machineRelay is the relay of the scanned Machine's site that reached it, and the site's relay token.
func (g *Service) machineRelay(ctx context.Context, name string) (nodessh.Relay, error) {
	machine, err := g.readMachine(ctx, name)
	if err != nil {
		return nodessh.Relay{}, fmt.Errorf("read scanned Machine %s: %w", name, err)
	}
	site, endpoint := machine.Spec.Site, machine.Status.Entry.Via
	if _, _, err := net.SplitHostPort(endpoint); site == "" || err != nil {
		return nodessh.Relay{}, fmt.Errorf("the scanned Machine has no valid site relay endpoint (%q)", endpoint)
	}
	secret, err := g.rawClient.CoreV1().Secrets(stationv1alpha1.RelayTokenNamespace).Get(ctx, stationv1alpha1.RelayTokenSecretName(site), metav1.GetOptions{})
	if err != nil || len(secret.Data["token"]) == 0 {
		return nodessh.Relay{}, fmt.Errorf("the site relay token for %s is unavailable", site)
	}
	return nodessh.Relay{Endpoint: endpoint, Token: string(secret.Data["token"])}, nil
}

// scannedEntry is what discovery recorded of a scanned Machine: how it is logged in to, and where it stands.
type scannedEntry struct {
	address, hostKey, algorithm, site string
	port                              int32
	admitted                          bool
}

func scannedEntryOf(machine *stationv1alpha1.Machine) scannedEntry {
	entry := machine.Status.Entry
	return scannedEntry{
		address: entry.Address, port: entry.Port, hostKey: entry.HostKeyFingerprint, algorithm: entry.HostKeyAlgorithm,
		site: machine.Spec.Site, admitted: machine.Spec.Admit != nil,
	}
}

// scannedCandidate reads the scanned Machine the request names and takes its address, port and host key, which the
// request may only repeat.
func (g *Service) scannedCandidate(
	ctx context.Context, request *createNodeJoinRequest, portProvided bool,
) (*stationv1alpha1.Machine, error) {
	candidate, err := g.readMachine(ctx, request.MachineName)
	if err != nil {
		return nil, &refusal{status: http.StatusBadRequest, message: "scanned Machine is unavailable"}
	}
	entry := scannedEntryOf(candidate)
	// What the request leaves out is as it was scanned.
	asked := entry
	asked.address = request.Address
	asked.hostKey = cmp.Or(request.HostKey, entry.hostKey)
	asked.algorithm = cmp.Or(request.HostKeyAlgorithm, entry.algorithm)
	if portProvided {
		asked.port = request.Port
	}
	complete := entry.address != "" && entry.hostKey != "" && entry.algorithm != ""
	switch {
	case candidate.Status.Phase == "Joined" || candidate.Status.ClusterID != "" || candidate.Status.NodeName != "":
		return nil, conflict("scanned Machine is already a joined node")
	case !complete || asked != entry:
		return nil, conflict("scanned candidate identity changed; refresh discovery and review the host key")
	case entry.admitted:
		return nil, conflict("scanned Machine already has an admission")
	}
	request.Address, request.Port = entry.address, entry.port
	request.HostKey, request.HostKeyAlgorithm = entry.hostKey, entry.algorithm
	return candidate, nil
}

// claimScannedMachine records the join's admission on the scanned Machine, if it is still the one the login
// reached, and marks join as its claimant. The patch carries the version read, so a concurrent change refuses it.
func (g *Service) claimScannedMachine(
	ctx context.Context, candidate *stationv1alpha1.Machine, request createNodeJoinRequest, join *rlarkv1alpha1.NodeJoin,
) error {
	changed := conflict("scanned Machine changed before its admission was recorded; refresh and retry")
	latest, err := g.readMachine(ctx, candidate.Name)
	if err != nil {
		return changed
	}
	if latest.UID != candidate.UID || scannedEntryOf(latest) != scannedEntryOf(candidate) {
		return conflict("scanned candidate identity changed; refresh discovery and review before joining")
	}
	claim := uuid.NewString()
	patch, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"resourceVersion": latest.ResourceVersion, "annotations": map[string]string{nodeJoinMachineClaim: claim},
		},
		"spec": map[string]any{"admit": stationv1alpha1.MachineAdmit{
			ClusterID: request.ClusterID, Type: stationv1alpha1.MachineCategoryServer, Model: request.MachineModel, Labels: request.Labels,
			RequestedBy: join.Spec.RequestedBy, RequestedAt: metav1.Now(),
		}},
	})
	if _, err := g.machines().Patch(ctx, latest.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return changed
	}
	join.Labels[stationv1alpha1.MachineLabel] = candidate.Name
	join.Annotations[nodeJoinMachineClaim] = claim
	join.Annotations[nodeJoinMachineUID] = string(candidate.UID)
	return nil
}

// clearNodeJoinMachineAdmission takes back the admission the join recorded on its scanned Machine, if it is still there.
func (g *Service) clearNodeJoinMachineAdmission(ctx context.Context, j *rlarkv1alpha1.NodeJoin) error {
	claim := j.Annotations[nodeJoinMachineClaim]
	if claim == "" {
		return nil
	}
	name, uid := j.Labels[stationv1alpha1.MachineLabel], types.UID(j.Annotations[nodeJoinMachineUID])
	machine, err := g.readMachine(ctx, name)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	admit := machine.Spec.Admit
	if machine.UID != uid || machine.Annotations[nodeJoinMachineClaim] != claim || admit == nil {
		return nil
	}
	// A withdrawal in the Machine list takes the admission away and leaves the claim: one given since is not the join's.
	if admit.ClusterID != j.Spec.ClusterID || admit.RequestedBy != j.Spec.RequestedBy ||
		admit.Type != stationv1alpha1.MachineCategoryServer {
		return fmt.Errorf("machine %s admission changed; it was left in place", name)
	}
	patch, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"resourceVersion": machine.ResourceVersion, "annotations": map[string]any{nodeJoinMachineClaim: nil},
		},
		"spec": map[string]any{"admit": nil},
	})
	_, err = g.machines().Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
	return err
}
