package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
)

// joinClear takes away what a join left, as far as it got, and then its record.
type joinClear struct {
	g                *Service
	j                *rlarkv1alpha1.NodeJoin
	namespace, actor string
	// password logs in to the machine; without one, or with machineGone, the machine is left as it is.
	password, sudoPassword []byte
	machineGone            bool
	// steps are what was done so far, a line a step.
	steps []string
}

func (r *joinClear) did(format string, args ...any) {
	r.steps = append(r.steps, fmt.Sprintf(format, args...))
}

// installReached is whether the join's code may have been redeemed: its install stage ran, or a later one.
func installReached(j *rlarkv1alpha1.NodeJoin) bool {
	return slices.Index(joinStages, j.Status.Stage) >= slices.Index(joinStages, stageInstall) ||
		slices.ContainsFunc(j.Status.Stages, func(s rlarkv1alpha1.ClusterProvisionStage) bool {
			return s.Name == stageInstall && s.State != rlarkv1alpha1.ClusterProvisionStagePending && s.State != rlarkv1alpha1.ClusterProvisionStageSkipped
		})
}

// lacksNodeUID is whether the join's installer may have made a Node whose UID it never reported.
func lacksNodeUID(j *rlarkv1alpha1.NodeJoin) bool {
	return j.Status.Phase != rlarkv1alpha1.ClusterProvisionSucceeded && installReached(j) && j.Annotations[nodeJoinNodeUID] == ""
}

// run clears the join. One that succeeded leaves its node in the cluster: only its record goes (a node is removed on
// its own page). One without its Node's UID is cleared without looking a Node up by name.
func (r *joinClear) run(ctx context.Context) error {
	var err error
	preserved := false
	switch {
	case r.j.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded:
	case lacksNodeUID(r.j):
		preserved, err = r.withoutNodeUID(ctx)
	case installReached(r.j):
		err = r.removeJoinedNode(ctx)
	default:
		err = r.unredeemed(ctx)
	}
	if err != nil {
		return err
	}
	if !preserved {
		if err := r.g.clearNodeJoinMachineAdmission(ctx, r.j); err != nil {
			return err
		}
		if r.j.Annotations[nodeJoinMachineClaim] != "" {
			r.did("cleared the scanned Machine admission")
		}
	}
	options := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &r.j.UID, ResourceVersion: &r.j.ResourceVersion}}
	if err := r.g.kubeClient.RlinfV1alpha1().NodeJoins().Delete(ctx, r.j.Name, options); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	r.did("deleted the record of this SSH join")
	return nil
}

// withoutNodeUID clears an unverified attempt without ever looking up a native Node by name. It answers whether it left
// the admission, and all it stands for, in place.
func (r *joinClear) withoutNodeUID(ctx context.Context) (preserved bool, err error) {
	j := r.j
	receipt, err := readJoinAdmissionCleanup(j)
	if err != nil {
		return false, err
	}
	object, err := r.g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(r.namespace).Get(ctx, j.Spec.NodeName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if receipt.AdmissionUID == "" && r.machineGone && j.Status.Facts.AdmissionIssuedAt != nil && j.Status.Facts.DeclaredHub {
			return false, admissionCleanupConflict(j, "issued admission is missing, so the SSH join and its Hub declaration require ownership verification")
		}
		return false, r.unredeemed(ctx)
	}
	if err != nil {
		return false, err
	}
	admission, err := fromUnstructured[stationv1alpha1.NodeAdmission](object)
	if err != nil {
		return false, err
	}
	issuedByJoin := admission.Annotations[stationidentity.SSHJoinUIDAnnotation] == string(j.UID)
	redeemed := !admission.Spec.RedeemedAt.IsZero() || admission.Spec.PublicKey != ""
	switch {
	case issuedByJoin && !redeemed:
		if err := r.g.retireJoinAdmission(ctx, j, r.namespace, admission, receipt); err != nil {
			return false, err
		}
		return false, r.unredeemed(ctx)
	case receipt.AdmissionUID != "":
		return false, admissionCleanupConflict(j, "an Admission that replaced or consumed the retired code is still present")
	case !r.machineGone:
		return false, fmt.Errorf("the admission may already belong to a Node; use Site Nodes to inspect it or select machine_gone to clear only the SSH attempt")
	}
	r.did("Preserved the admission and tunnel because native Node ownership could not be established")
	return true, nil
}

// unredeemed takes away what a join left before its code's line ran: what it put on the machine, when the password is
// given, and its declaration of the machine as a hub.
func (r *joinClear) unredeemed(ctx context.Context) error {
	if err := r.machine(ctx); err != nil {
		return err
	}
	facts := r.j.Status.Facts
	if !facts.DeclaredHub {
		return nil
	}
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		network, err := r.g.siteNetwork(ctx)
		if err != nil {
			return err
		}
		provisioning.RemoveNode(network, r.j.Spec.ClusterID, r.j.Spec.NodeName, facts.PublicKey, facts.TunnelAddress)
		_, err = r.g.updateSiteNetwork(ctx, network)
		return err
	})
	if err != nil {
		return fmt.Errorf("take the machine's hub declaration out of the SiteNetwork: %w", err)
	}
	r.did("SiteNetwork: removed the hub declaration of %s (tunnel address %s released)", r.j.Spec.NodeName, facts.TunnelAddress)
	return nil
}

// machine puts the machine back: the tunnel, when its stage began, and RLark's login key.
func (r *joinClear) machine(ctx context.Context) error {
	address := r.j.Spec.Machine.Address
	tunnelBegun := slices.ContainsFunc(r.j.Status.Stages, func(s rlarkv1alpha1.ClusterProvisionStage) bool {
		return s.Name == stageTunnel && s.State != rlarkv1alpha1.ClusterProvisionStagePending && s.State != rlarkv1alpha1.ClusterProvisionStageSkipped
	})
	untouched := r.machineGone || len(r.password) == 0
	switch {
	case untouched && tunnelBegun:
		r.did("machine %s untouched (no password, or gone): its tunnel service is still there", address)
		return nil
	case untouched:
		r.did("machine %s untouched (no password, or gone): the join had built no tunnel on it; RLark's login key may be in root's authorized_keys", address)
		return nil
	}
	machine, _, err := r.g.dialNodeJoinMachine(ctx, r.j, r.password, r.sudoPassword)
	if err != nil {
		return fmt.Errorf("log in to %s@%s: %w", r.j.Spec.Machine.User, address, err)
	}
	defer func() { _ = machine.Close() }()
	if tunnelBegun {
		if err := r.g.clearJoinTunnel(ctx, machine, r.j); err != nil {
			return fmt.Errorf("remove the tunnel on the machine: %w", err)
		}
	}
	if err := provisioning.ForgetLoginKey(ctx, machine); err != nil {
		return err
	}
	if tunnelBegun {
		r.did("machine %s: removed the tunnel this join built and RLark's login key; the tunnel key and installer stay on the machine", address)
	} else {
		r.did("machine %s: removed RLark's login key; the join had built no tunnel on it, and its installer stays", address)
	}
	return nil
}

// clearJoinTunnel takes the join's tunnel off the machine. A worker left there is reset only once the member's API shows
// its Node absent; a host that no longer names this join is first taken over (authorizeTakeover).
func (g *Service) clearJoinTunnel(ctx context.Context, machine provisioning.Machine, j *rlarkv1alpha1.NodeJoin) error {
	host := joinHostOf(j)
	// A removal begun on the machine goes to its end, also when the administrator's browser leaves.
	begun := context.WithoutCancel(ctx)
	out, err := machine.Run(begun, host.script("clear_tunnel"), nil, nil)
	if err != nil && hasHostReason(out, "worker_credentials") {
		if j.Status.HostKey == "" {
			return errors.New("the SSH host fingerprint is required before resetting a worker")
		}
		if err := g.confirmNativeNodeAbsent(ctx, j); err != nil {
			return err
		}
		host.mayResetWorker = true
		out, err = machine.Run(begun, host.script("clear_tunnel"), nil, nil)
	}
	if err != nil && hasHostReason(out, "ownership_missing") {
		host.mayResetWorker = false
		if host.inspected, err = g.authorizeTakeover(ctx, machine, j); err != nil {
			return err
		}
		_, err = machine.Run(begun, host.script("clear_takeover"), nil, nil)
	}
	return err
}

// removeJoinedNode submits a repeatable removal of the native Node recorded by the installer.
func (r *joinClear) removeJoinedNode(ctx context.Context) error {
	j, uid := r.j, r.j.Annotations[nodeJoinNodeUID]
	requestID := "clear-" + string(j.UID)
	name := stationidentity.NodeOperationName(j.Spec.ClusterID, requestID)
	operation, err := toUnstructured(&stationv1alpha1.NodeOperation{
		TypeMeta: metav1.TypeMeta{APIVersion: stationv1alpha1.GroupVersion.String(), Kind: "NodeOperation"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   r.namespace,
			Annotations: map[string]string{stationidentity.SSHJoinUIDAnnotation: string(j.UID)},
		},
		Spec: stationv1alpha1.NodeOperationSpec{
			RequestID: requestID, Action: "Remove", ClusterID: j.Spec.ClusterID,
			NodeName: j.Spec.NodeName, NodeUID: uid, RequestedBy: r.actor,
		},
	})
	if err != nil {
		return err
	}
	resource := r.g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(r.namespace)
	// The request ID is the join's own, so an existing removal of it is this one's when it carries the join's UID.
	if _, err := resource.Create(ctx, operation, metav1.CreateOptions{}); apierrors.IsAlreadyExists(err) {
		current, err := resource.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if current.GetDeletionTimestamp() != nil || current.GetAnnotations()[stationidentity.SSHJoinUIDAnnotation] != string(j.UID) {
			return fmt.Errorf("the existing removal does not belong to this SSH join")
		}
	} else if err != nil {
		return fmt.Errorf("submit the removal of node %s: %w", j.Spec.NodeName, err)
	}
	r.did("submitted the removal of node %s (UID %s, operation %s)", j.Spec.NodeName, uid, name)
	return nil
}
