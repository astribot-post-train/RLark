package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	nodeJoinMachineClaim               = "station.rlark.io/ssh-join-machine-claim"
	nodeJoinMachineUID                 = "station.rlark.io/ssh-join-machine-uid"
	nodeJoinMachineAnnotation          = "station.rlark.io/machine"
	nodeJoinTypeAnnotation             = "station.rlark.io/machine-type"
	NodeJoinModelAnnotation            = "station.rlark.io/machine-model"
	nodeJoinHostKeyAnnotation          = "station.rlark.io/host-key"
	nodeJoinHostKeyAlgorithmAnnotation = "station.rlark.io/host-key-algorithm"
	nodeJoinInstallLabelsAnnotation    = "station.rlark.io/install-labels"
	nodeJoinReasonAnnotation           = "station.rlark.io/join-reason"
	nodeJoinRelayUnavailable           = "RelayUnavailable"
)

// readMachine reads the Machine discovery recorded.
func (g *Service) readMachine(ctx context.Context, name string) (*stationv1alpha1.Machine, error) {
	object, err := g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	return fromUnstructured[stationv1alpha1.Machine](object)
}

// machineRelay is the relay of the scanned Machine's site that reached it, and the site's relay token.
func (g *Service) machineRelay(ctx context.Context, name string) (string, string, error) {
	machine, err := g.readMachine(ctx, name)
	if err != nil {
		return "", "", fmt.Errorf("read scanned Machine %s: %w", name, err)
	}
	site, endpoint := machine.Spec.Site, machine.Status.Entry.Via
	if _, _, err := net.SplitHostPort(endpoint); site == "" || err != nil {
		return "", "", fmt.Errorf("the scanned Machine has no valid site relay endpoint (%q)", endpoint)
	}
	secret, err := g.rawClient.CoreV1().Secrets("default").Get(ctx, "station-relay-token-"+site, metav1.GetOptions{})
	if err != nil || len(secret.Data["token"]) == 0 {
		return endpoint, "", fmt.Errorf("the site relay token for %s is unavailable", site)
	}
	return endpoint, string(secret.Data["token"]), nil
}

func (g *Service) clearNodeJoinMachineAdmission(ctx context.Context, j *rlarkv1alpha1.NodeJoin) error {
	name, uid, claim := j.Annotations[nodeJoinMachineAnnotation], types.UID(j.Annotations[nodeJoinMachineUID]), j.Annotations[nodeJoinMachineClaim]
	if name == "" || uid == "" || claim == "" {
		return nil
	}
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
	if admit.ClusterID != j.Spec.ClusterID || admit.Type != stationv1alpha1.MachineCategoryServer || admit.RequestedBy != j.Spec.RequestedBy {
		return fmt.Errorf("machine %s admission changed; it was left in place", name)
	}
	patch, _ := json.Marshal(map[string]interface{}{
		"metadata": map[string]interface{}{"resourceVersion": machine.ResourceVersion, "annotations": map[string]interface{}{nodeJoinMachineClaim: nil}},
		"spec":     map[string]interface{}{"admit": nil},
	})
	_, err = g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
	return err
}

// dialNodeJoinMachine logs in to the join's machine, which must show the host key it was scanned with, or the one the
// request gave, or the one its first login showed. A scanned machine is reached through its site's relay when the
// management plane cannot dial it directly.
func (g *Service) dialNodeJoinMachine(ctx context.Context, j *rlarkv1alpha1.NodeJoin, password, sudoPassword []byte) (provisioning.Machine, string, error) {
	if len(sudoPassword) == 0 {
		sudoPassword = password
	}
	machine, name := joinMachine(j), j.Annotations[nodeJoinMachineAnnotation]
	hostKey, algorithm := joinHostKey(j), j.Annotations[nodeJoinHostKeyAlgorithmAnnotation]
	connected, shown, err := g.provisionDial(ctx, machine, password, sudoPassword, hostKey, algorithm)
	var failure *nodessh.Error
	if name == "" || !errors.As(err, &failure) || failure.Reason != nodessh.Unreachable {
		return connected, shown, err
	}
	// A cancelled login must say so, not that the relay is unavailable.
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	endpoint, token, err := g.machineRelay(ctx, name)
	if err != nil {
		return nil, "", &nodessh.Error{Reason: nodeJoinRelayUnavailable, Err: fmt.Errorf("the machine is unreachable directly, and its site relay is unavailable: %v", err)}
	}
	return provisioning.DialMachineRelay(ctx, machine, password, sudoPassword, hostKey, algorithm, endpoint, token)
}

// joinHostKey is the host key the join's machine must show: the one it showed first, or before that the one it was
// scanned with or the request gave.
func joinHostKey(j *rlarkv1alpha1.NodeJoin) string {
	return cmp.Or(j.Status.HostKey, j.Annotations[nodeJoinHostKeyAnnotation])
}

func machineAdmissionForServer(request createNodeJoinRequest, actor string, now time.Time) stationv1alpha1.MachineAdmit {
	return stationv1alpha1.MachineAdmit{
		ClusterID: request.ClusterID, Type: stationv1alpha1.MachineCategoryServer, Model: request.MachineModel, Labels: request.Labels,
		RequestedBy: actor, RequestedAt: metav1.NewTime(now),
	}
}

func nodeJoinAnnotations(request createNodeJoinRequest, hostKey string) map[string]string {
	labels, _ := json.Marshal(request.Labels)
	return map[string]string{
		nodeJoinMachineAnnotation:          request.MachineName,
		nodeJoinTypeAnnotation:             "Server",
		NodeJoinModelAnnotation:            request.MachineModel,
		nodeJoinHostKeyAnnotation:          hostKey,
		nodeJoinHostKeyAlgorithmAnnotation: request.HostKeyAlgorithm,
		nodeJoinInstallLabelsAnnotation:    string(labels),
		nodeJoinReasonAnnotation:           "SSH",
	}
}
