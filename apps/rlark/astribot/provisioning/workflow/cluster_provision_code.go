package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/kubewrite"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// codeMachineWithin is how long a machine has to become the control plane once it redeemed its code.
const codeMachineWithin = 2 * time.Hour

// IssueProvisionCode gives out the code of a making that waits for its machine, once its site is declared. A new code
// takes the place of the one before.
func (g *Service) IssueProvisionCode(
	ctx context.Context, p *rlarkv1alpha1.ClusterProvision, actor string, ttlSeconds int64,
) (issued nodeadmission.Issued, err error) {
	declared := stageOf(p.Status.Stages, stageDeclare).State == rlarkv1alpha1.ClusterProvisionStageDone
	if p.Spec.Machine != nil || !declared || p.Status.Stage != stageControlPlane {
		return issued, refuse.Conflict("a code is given out for a machine that joins by one, while its cluster waits for it (stage " +
			stageControlPlane + "): this is " + p.Status.Stage)
	}
	// The admission stands where the cluster's agent will be.
	if err := kubewrite.CreateNamespace(ctx, g.rawClient, p.Name); err != nil {
		return issued, fmt.Errorf("make the cluster's namespace: %w", err)
	}
	facts := p.Status.Facts
	issued, refused := g.admissionService().Issue(ctx, actor, p.Name, &nodeadmission.IssueRequest{
		ClusterID: p.Name, NodeName: p.Spec.NodeName, Address: facts.TunnelAddress, TTLSeconds: ttlSeconds, Public: true,
		ControlPlane: &stationv1alpha1.NodeAdmissionControlPlane{
			Name: facts.ControlPlaneName, PodSubnet: facts.PodSubnet, ServiceSubnet: facts.ServiceSubnet,
		},
	}, map[string]string{ownership.ProvisionUID: string(p.UID)})
	if refused != nil {
		return issued, refused
	}
	return issued, nil
}

// handedOver is what the machine that became the control plane by its code handed over.
func (g *Service) handedOver(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (*corev1.Secret, error) {
	secrets := g.rawClient.CoreV1().Secrets(stationresource.ControlPlaneNamespace)
	return secrets.Get(ctx, stationresource.ControlPlaneSecretName(p.Name), metav1.GetOptions{})
}

// codeMachine is the first machine of a making that joins by a code: a leaf, declared by its admission.
type codeMachine struct{ *provisionRun }

func (r codeMachine) declare(ctx context.Context) (string, error) { return r.declareSite(ctx, "leaf") }

func (r codeMachine) adminConf(ctx context.Context) ([]byte, error) {
	secret, err := r.g.handedOver(ctx, r.p)
	if err != nil {
		return nil, err
	}
	return secret.Data[stationresource.ControlPlaneKubeconfig], nil
}

// giveStorage gives none: a storage goes to a cluster with its credential, which an administrator gives to a machine
// RLark does not log in to.
func (r codeMachine) giveStorage(context.Context) (string, error) {
	return "no storage was given to the cluster: its machine joined by a code", nil
}

// controlPlane waits for the machine of the code to have become the control plane: as long as the code is open,
// and once it is redeemed for codeMachineWithin. It stops when no code is open any more, or when neither a code nor the
// management API has been there for an hour.
func (r codeMachine) controlPlane(ctx context.Context) (string, error) {
	p := r.p
	for lastCode := time.Now(); ; time.Sleep(2 * r.g.waitStep) {
		secret, err := r.g.handedOver(ctx, p)
		if err == nil {
			return r.takeControlPlane(ctx, secret)
		}
		var admission stationv1alpha1.NodeAdmission
		if apierrors.IsNotFound(err) {
			admission, err = typedobject.Get[stationv1alpha1.NodeAdmission](ctx, r.g.admissions(p.Name), p.Spec.NodeName)
		}
		if err == nil {
			lastCode = time.Now()
		}
		progress, ended := codeProgress(&admission, err, time.Since(lastCode) > time.Hour)
		if ended != nil {
			return "", ended
		}
		r.line(ctx, stageControlPlane, progress)
	}
}

// codeProgress says what is waited for, or why nothing is any longer: the admission of the code was read, or err says why
// it was not; overdue, none was for an hour.
func codeProgress(admission *stationv1alpha1.NodeAdmission, err error, overdue bool) (string, error) {
	switch {
	case apierrors.IsNotFound(err) && overdue:
		return "", errors.New("no code was given out in an hour: retry, then give one out")
	case apierrors.IsNotFound(err):
		return "waiting for a code to be given out", nil
	case err != nil && overdue:
		return "", fmt.Errorf("the code could not be read for an hour: %w", err)
	case err != nil:
		return "reading the code again: " + err.Error(), nil
	}
	view := nodeadmission.ViewOf(admission, time.Now())
	switch view.State {
	case nodeadmission.StateExpired:
		return "", errors.New("the code expired or was withdrawn before a machine redeemed it: give out another, then retry")
	case nodeadmission.StatePending:
		return "waiting for the machine to redeem the code, until " + view.ExpiresAt, nil
	}
	if redeemed, _ := time.Parse(time.RFC3339, view.RedeemedAt); time.Since(redeemed) > codeMachineWithin {
		return "", fmt.Errorf("the machine redeemed the code at %s and has not become the control plane in %s: "+
			"see the installer's output on it, then retry, or give out another code first to run the line again", view.RedeemedAt, codeMachineWithin)
	}
	return "the machine redeemed the code at " + view.RedeemedAt + " and becomes the control plane: its output is on the machine", nil
}

// takeControlPlane records what the machine handed over, once its API is reached.
func (r codeMachine) takeControlPlane(ctx context.Context, secret *corev1.Secret) (string, error) {
	facts := &r.p.Status.Facts
	facts.RegistryCA = string(secret.Data[stationresource.ControlPlaneRegistryCA])
	facts.GPUs = provisioning.CountGPUs(strings.Split(string(secret.Data[stationresource.ControlPlaneGPUs]), "\n"))
	if err := r.g.awaitAPI(ctx, facts.TunnelAddress); err != nil {
		return "", err
	}
	return fmt.Sprintf("the machine of the code is the control plane; %s; the API answers at %s:6443 through the tunnel",
		provisioning.DescribeGPUs(facts.GPUs), facts.TunnelAddress), nil
}

// forgetControlPlane deletes what the machine handed over: RLark has accounts of its own in the cluster.
func (g *Service) forgetControlPlane(ctx context.Context, cluster string) error {
	secrets := g.rawClient.CoreV1().Secrets(stationresource.ControlPlaneNamespace)
	return client.IgnoreNotFound(secrets.Delete(ctx, stationresource.ControlPlaneSecretName(cluster), metav1.DeleteOptions{}))
}

// putBack takes away the admission of the code, which is the making's own, and what the machine handed over; the machine
// itself is its operator's to undo.
func (r codeMachine) putBack(ctx context.Context, _ bool, steps *clearSteps) error {
	p := r.p
	admissions := r.g.admissions(p.Name)
	admission, err := admissions.Get(ctx, p.Spec.NodeName, metav1.GetOptions{})
	if err == nil && admission.GetAnnotations()[ownership.ProvisionUID] == string(p.UID) {
		err = admissions.Delete(ctx, p.Spec.NodeName, *metav1.NewPreconditionDeleteOptions(string(admission.GetUID())))
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("withdraw the code of %s: %w", p.Spec.NodeName, err)
	}
	if err := r.g.forgetControlPlane(ctx, p.Name); err != nil {
		return err
	}
	steps.did("machine %s: its code and what it handed over are deleted; "+
		"if it already is the control plane, run sudo %s/station-bootstrap control-plane undo on it", p.Spec.NodeName, provisioning.BootstrapDir)
	return nil
}
