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
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// joinClear takes away what a join left, as far as it got, and then its record. It is the join's run, not started: it
// logs in to the machine with the request's password, and without one, or with machineGone, leaves it as it is.
type joinClear struct {
	*nodeJoinRun
	actor       string
	machineGone bool
	steps       clearSteps
}

// ClearNodeJoin clears owned tunnel state before installation, or submits a UID-bound removal for an interrupted
// installation. Successful joins can be removed from history without removing their nodes.
func (g *Service) ClearNodeJoin(
	ctx context.Context, j *rlarkv1alpha1.NodeJoin, namespace, actor string, request StoppedRunRequest,
) (Cleared, error) {
	clearing, err := g.startJoinClear(j, namespace, actor, request)
	if err != nil {
		return Cleared{}, err
	}
	defer clearing.end()
	stopped := clearing.takeBack(ctx)
	return Cleared{Steps: clearing.steps, Stopped: stopped}, nil
}

// startJoinClear holds the join for its clear, which logs in as the request's user when it gives one, or says why it
// cannot be cleared.
func (g *Service) startJoinClear(j *rlarkv1alpha1.NodeJoin, namespace, actor string, request StoppedRunRequest) (*joinClear, error) {
	if j.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning || !g.nodeJoins.start(j.Name) {
		return nil, refuse.Conflict("the join of " + j.Spec.NodeName + " is running")
	}
	if lacksNodeUID(j) && !request.MachineGone && request.Password == "" {
		g.nodeJoins.end(j.Name)
		return nil, refuse.Conflict("the SSH join has no verified original Node UID; " +
			"provide the SSH password or select machine_gone to abandon the attempt")
	}
	j.Spec.Machine.User = cmp.Or(strings.TrimSpace(request.User), j.Spec.Machine.User)
	run := g.newNodeJoinRun(j.Name, namespace, request.Password, request.SudoPassword)
	run.j = j
	return &joinClear{nodeJoinRun: run, actor: actor, machineGone: request.MachineGone}, nil
}

// lacksNodeUID is whether the join's installer may have made a Node whose UID it never reported: once its install stage
// ran, its code may have been redeemed.
func lacksNodeUID(j *rlarkv1alpha1.NodeJoin) bool {
	installerRan := j.Status.Phase != rlarkv1alpha1.ClusterProvisionSucceeded && stageBegun(j.Status.Stages, stageInstall)
	return installerRan && j.Annotations[nodeJoinNodeUID] == ""
}

// clearPlan is what a clear does about the Node that may have come of the join's code.
type clearPlan int

const (
	// leaveNode: the join succeeded, and its node stays in the cluster (a node is removed on its own page).
	leaveNode clearPlan = iota
	// removeNode: the installer reported the Node it made.
	removeNode
	// undoUnredeemed: no Node came of the code, so what the join left before its line ran is taken away.
	undoUnredeemed
	// retireAdmission: as undoUnredeemed, once the join's admission, still there and unused, is retired.
	retireAdmission
	// preserveAdmission: a Node may have come of the admission, which stays with all it stands for.
	preserveAdmission
)

// takeBack clears the join: what its attempt left, as far as it got, the admission it gave its scanned Machine, and its
// record.
func (r *joinClear) takeBack(ctx context.Context) error {
	plan, admission, err := r.plan(ctx)
	if err != nil {
		return err
	}
	switch plan {
	case removeNode:
		err = r.removeJoinedNode(ctx)
	case retireAdmission:
		if err = r.g.retireJoinAdmission(ctx, r.j, r.namespace, admission); err == nil {
			err = r.unredeemed(ctx)
		}
	case undoUnredeemed:
		err = r.unredeemed(ctx)
	case preserveAdmission:
		r.steps.did("Preserved the admission and tunnel because native Node ownership could not be established")
	}
	if err != nil {
		return err
	}
	if plan != preserveAdmission {
		claimed, err := r.g.clearNodeJoinMachineAdmission(ctx, r.j)
		if err != nil {
			return err
		}
		if claimed {
			r.steps.did("cleared the scanned Machine admission")
		}
	}
	joins := r.g.kubeClient.RlinfV1alpha1().NodeJoins()
	if err := deleteAsRead(ctx, r.j, joins.Delete); err != nil {
		return err
	}
	r.steps.did("deleted the record of this SSH join")
	return nil
}

// plan reads what the join's attempt came to, and answers with retireAdmission the admission to retire. For an attempt
// that may have made an unreported Node it goes by the admission of the node's name and by the one an earlier clear of
// the join retired; it never looks a native Node up by name.
func (r *joinClear) plan(ctx context.Context) (clearPlan, *stationv1alpha1.NodeAdmission, error) {
	j := r.j
	switch {
	case j.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded:
		return leaveNode, nil, nil
	case !stageBegun(j.Status.Stages, stageInstall):
		return undoUnredeemed, nil, nil
	case j.Annotations[nodeJoinNodeUID] != "":
		return removeNode, nil, nil
	}
	receipt, err := readJoinAdmissionCleanup(j)
	if err != nil {
		return 0, nil, err
	}
	admission, err := typedobject.Get[stationv1alpha1.NodeAdmission](ctx, r.g.admissions(r.namespace), j.Spec.NodeName)
	if apierrors.IsNotFound(err) {
		plan, err := r.planWithoutAdmission(receipt.AdmissionUID)
		return plan, nil, err
	}
	if err != nil {
		return 0, nil, err
	}
	plan, err := r.planWithAdmission(&admission, receipt.AdmissionUID)
	return plan, &admission, err
}

// planWithoutAdmission is the plan when no admission has the node's name. Not retired by this join, its code may have
// been redeemed: with the machine gone too, nothing shows whose the hub declaration is.
func (r *joinClear) planWithoutAdmission(retired types.UID) (clearPlan, error) {
	facts := r.j.Status.Facts
	mayBeRedeemed := facts.AdmissionIssuedAt != nil && retired == ""
	if mayBeRedeemed && facts.DeclaredHub && r.machineGone {
		return 0, admissionCleanupConflict(r.j,
			"issued admission is missing, so the SSH join and its Hub declaration require ownership verification")
	}
	return undoUnredeemed, nil
}

// planWithAdmission is the plan when an admission has the node's name; an earlier clear of the join retired the one of
// UID retired, if it is not empty.
func (r *joinClear) planWithAdmission(admission *stationv1alpha1.NodeAdmission, retired types.UID) (clearPlan, error) {
	switch unused := r.unusedCode(admission); {
	case unused && retired != "" && retired != admission.UID:
		return 0, admissionCleanupConflict(r.j, "the Admission identity does not match the original cleanup")
	case unused:
		return retireAdmission, nil
	case retired != "":
		return 0, admissionCleanupConflict(r.j, "an Admission that replaced or consumed the retired code is still present")
	case !r.machineGone:
		return 0, errors.New("the admission may already belong to a Node; " +
			"use Site Nodes to inspect it or select machine_gone to clear only the SSH attempt")
	}
	return preserveAdmission, nil
}

// unusedCode is whether the admission is of this join's own code, which no machine has redeemed.
func (r *joinClear) unusedCode(admission *stationv1alpha1.NodeAdmission) bool {
	issuedByJoin := admission.Annotations[stationv1alpha1.SSHJoinUIDAnnotation] == string(r.j.UID)
	return issuedByJoin && admission.Spec.RedeemedAt.IsZero() && admission.Spec.PublicKey == ""
}

// unredeemed takes away what a join left before its code's line ran: what it put on the machine, when the password is
// given, and its declaration of the machine as a hub.
func (r *joinClear) unredeemed(ctx context.Context) error {
	if err := r.putMachineBack(ctx); err != nil {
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

// putMachineBack puts the machine back: the tunnel, when its stage began, and RLark's login key.
func (r *joinClear) putMachineBack(ctx context.Context) error {
	machine := machineClear{
		address: r.j.Spec.Machine.Address, dial: r.dial, nothingBegun: "the join had built no tunnel on it",
		stillThere: "its tunnel service is still there",
	}
	if stageBegun(r.j.Status.Stages, stageTunnel) {
		machine.undo = func(machine provisioning.Machine) (string, error) {
			if err := r.g.clearJoinTunnel(ctx, machine, r.j); err != nil {
				return "", fmt.Errorf("remove the tunnel on the machine: %w", err)
			}
			return "removed the tunnel this join built and RLark's login key", nil
		}
	}
	// A join the Gateway stopped in before it wrote its first status has no host key: the password would go to whatever
	// answers at the address.
	untouched := r.machineGone || len(r.password) == 0 || r.j.Status.HostKey == ""
	return machine.run(ctx, untouched, &r.steps)
}

// removeJoinedNode submits a repeatable removal of the native Node recorded by the installer.
func (r *joinClear) removeJoinedNode(ctx context.Context) error {
	j, uid := r.j, r.j.Annotations[nodeJoinNodeUID]
	requestID := "clear-" + string(j.UID)
	name := stationv1alpha1.NodeOperationName(j.Spec.ClusterID, requestID)
	operation := &stationv1alpha1.NodeOperation{
		TypeMeta: metav1.TypeMeta{APIVersion: stationv1alpha1.GroupVersion.String(), Kind: "NodeOperation"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: r.namespace,
			Annotations: map[string]string{stationv1alpha1.SSHJoinUIDAnnotation: string(j.UID)}},
		Spec: stationv1alpha1.NodeOperationSpec{
			RequestID: requestID, Action: "Remove", ClusterID: j.Spec.ClusterID,
			NodeName: j.Spec.NodeName, NodeUID: uid, RequestedBy: r.actor,
		},
	}
	resource := r.g.stationClient.Resource(stationresource.NodeOperationGVR).Namespace(r.namespace)
	// The request ID is the join's own, so an existing removal of it is this one's when it carries the join's UID.
	if _, err := typedobject.Create(ctx, resource, operation); apierrors.IsAlreadyExists(err) {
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
