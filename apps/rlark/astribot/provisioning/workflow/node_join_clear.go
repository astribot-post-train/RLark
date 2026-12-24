package workflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// joinClear takes away what a join left, as far as it got, and then its record.
type joinClear struct {
	g                *Service
	j                *rlarkv1alpha1.NodeJoin
	namespace, actor string
	// password logs in to the machine; without one, or with machineGone, the machine is left as it is.
	password, sudoPassword []byte
	machineGone            bool
	steps                  clearSteps
}

// startJoinClear holds the join for its clear, which logs in as the request's user when it gives one, or says why it
// cannot be cleared.
func (g *Service) startJoinClear(j *rlarkv1alpha1.NodeJoin, namespace, actor string, request nodeJoinRequest) (*joinClear, error) {
	if j.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning || !g.nodeJoins.start(j.Name) {
		return nil, conflict("the join of " + j.Spec.NodeName + " is running")
	}
	if lacksNodeUID(j) && !request.MachineGone && request.Password == "" {
		g.nodeJoins.end(j.Name)
		return nil, conflict("the SSH join has no verified original Node UID; " +
			"provide the SSH password or select machine_gone to abandon the attempt")
	}
	j.Spec.Machine.User = cmp.Or(strings.TrimSpace(request.User), j.Spec.Machine.User)
	return &joinClear{
		g: g, j: j, namespace: namespace, actor: actor, machineGone: request.MachineGone,
		password: []byte(request.Password), sudoPassword: []byte(request.SudoPassword),
	}, nil
}

// lacksNodeUID is whether the join's installer may have made a Node whose UID it never reported: once its install stage
// ran, its code may have been redeemed.
func lacksNodeUID(j *rlarkv1alpha1.NodeJoin) bool {
	installerRan := j.Status.Phase != rlarkv1alpha1.ClusterProvisionSucceeded && stageBegun(j.Status.Stages, stageInstall)
	return installerRan && j.Annotations[nodeJoinNodeUID] == ""
}

// run clears the join: what its attempt left, the admission it gave its scanned Machine, and its record.
func (r *joinClear) run(ctx context.Context) error {
	preserved, err := r.attempt(ctx)
	if err != nil {
		return err
	}
	if !preserved {
		if err := r.g.clearNodeJoinMachineAdmission(ctx, r.j); err != nil {
			return err
		}
		if r.j.Annotations[nodeJoinMachineClaim] != "" {
			r.steps.did("cleared the scanned Machine admission")
		}
	}
	joins := r.g.kubeClient.RlinfV1alpha1().NodeJoins()
	if err := joins.Delete(ctx, r.j.Name, deleteAsRead(r.j)); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	r.steps.did("deleted the record of this SSH join")
	return nil
}

// attempt takes away what the join's attempt left, as far as it got; it answers whether it left the admission, and all
// it stands for, in place. A join that succeeded leaves its node in the cluster (a node is removed on its own page).
func (r *joinClear) attempt(ctx context.Context) (preserved bool, err error) {
	switch {
	case r.j.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded:
		return false, nil
	case lacksNodeUID(r.j):
		return r.withoutNodeUID(ctx)
	case stageBegun(r.j.Status.Stages, stageInstall):
		return false, r.removeJoinedNode(ctx)
	}
	return false, r.unredeemed(ctx)
}

// withoutNodeUID clears an unverified attempt without ever looking up a native Node by name; it answers as attempt does.
func (r *joinClear) withoutNodeUID(ctx context.Context) (preserved bool, err error) {
	j := r.j
	receipt, err := readJoinAdmissionCleanup(j)
	if err != nil {
		return false, err
	}
	admission, err := typedobject.Get[stationv1alpha1.NodeAdmission](ctx, r.g.admissions(r.namespace), j.Spec.NodeName)
	if apierrors.IsNotFound(err) {
		return false, r.withoutAdmission(ctx, receipt)
	}
	if err != nil {
		return false, err
	}
	issuedByJoin := admission.Annotations[stationv1alpha1.SSHJoinUIDAnnotation] == string(j.UID)
	redeemed := !admission.Spec.RedeemedAt.IsZero() || admission.Spec.PublicKey != ""
	switch {
	case issuedByJoin && !redeemed:
		if err := r.g.retireJoinAdmission(ctx, j, r.namespace, &admission, receipt); err != nil {
			return false, err
		}
		return false, r.unredeemed(ctx)
	case receipt.AdmissionUID != "":
		return false, admissionCleanupConflict(j, "an Admission that replaced or consumed the retired code is still present")
	case !r.machineGone:
		return false, errors.New("the admission may already belong to a Node; " +
			"use Site Nodes to inspect it or select machine_gone to clear only the SSH attempt")
	}
	r.steps.did("Preserved the admission and tunnel because native Node ownership could not be established")
	return true, nil
}

// withoutAdmission clears an unverified attempt whose admission is gone. When this join did not retire the admission
// itself, its code may have been redeemed: with the machine gone too, nothing shows whose the hub declaration is.
func (r *joinClear) withoutAdmission(ctx context.Context, receipt joinAdmissionCleanup) error {
	facts := r.j.Status.Facts
	retiredHere := receipt.AdmissionUID != ""
	declaredAndIssued := facts.DeclaredHub && facts.AdmissionIssuedAt != nil
	if declaredAndIssued && !retiredHere && r.machineGone {
		return admissionCleanupConflict(r.j,
			"issued admission is missing, so the SSH join and its Hub declaration require ownership verification")
	}
	return r.unredeemed(ctx)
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
	_, err := r.g.editSiteNetwork(ctx, func(network *stationv1alpha1.SiteNetwork) error {
		provisioning.RemoveNode(network, r.j.Spec.ClusterID, r.j.Spec.NodeName, facts.PublicKey, facts.TunnelAddress)
		return nil
	})
	if err != nil {
		return fmt.Errorf("take the machine's hub declaration out of the SiteNetwork: %w", err)
	}
	r.steps.did("SiteNetwork: removed the hub declaration of %s (tunnel address %s released)", r.j.Spec.NodeName, facts.TunnelAddress)
	return nil
}

// machine puts the machine back: the tunnel, when its stage began, and RLark's login key.
func (r *joinClear) machine(ctx context.Context) error {
	address := r.j.Spec.Machine.Address
	tunnelBegun := stageBegun(r.j.Status.Stages, stageTunnel)
	untouched := r.machineGone || len(r.password) == 0
	switch {
	case untouched && tunnelBegun:
		r.steps.did("machine %s untouched (no password, or gone): its tunnel service is still there", address)
		return nil
	case untouched:
		r.steps.did("machine %s untouched (no password, or gone): the join had built no tunnel on it; "+
			"RLark's login key may be in root's authorized_keys", address)
		return nil
	}
	machine, _, err := r.g.dialJoinMachine(ctx, joinLoginOf(r.j), r.password, r.sudoPassword)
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
		r.steps.did("machine %s: removed the tunnel this join built and RLark's login key; the tunnel key and installer stay on the machine", address)
	} else {
		r.steps.did("machine %s: removed RLark's login key; the join had built no tunnel on it, and its installer stays", address)
	}
	return nil
}

// removeJoinedNode submits a repeatable removal of the native Node recorded by the installer.
func (r *joinClear) removeJoinedNode(ctx context.Context) error {
	j, uid := r.j, r.j.Annotations[nodeJoinNodeUID]
	requestID := "clear-" + string(j.UID)
	name := stationidentity.NodeOperationName(j.Spec.ClusterID, requestID)
	operation, err := typedobject.Encode(&stationv1alpha1.NodeOperation{
		TypeMeta: metav1.TypeMeta{APIVersion: stationv1alpha1.GroupVersion.String(), Kind: "NodeOperation"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   r.namespace,
			Annotations: map[string]string{stationv1alpha1.SSHJoinUIDAnnotation: string(j.UID)},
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
		if current.GetDeletionTimestamp() != nil || current.GetAnnotations()[stationv1alpha1.SSHJoinUIDAnnotation] != string(j.UID) {
			return fmt.Errorf("the existing removal does not belong to this SSH join")
		}
	} else if err != nil {
		return fmt.Errorf("submit the removal of node %s: %w", j.Spec.NodeName, err)
	}
	r.steps.did("submitted the removal of node %s (UID %s, operation %s)", j.Spec.NodeName, uid, name)
	return nil
}
