package workflow

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// codeMachineWithin is how long a machine has to become the control plane once it redeemed its code.
const codeMachineWithin = 2 * time.Hour

// codeWait is how often the Gateway looks for the machine of a code.
var codeWait = 10 * time.Second

// HandleClusterProvisionCode answers POST /api/v1/cluster-provisions/:name/code: a code for the machine that becomes
// the new cluster's control plane, once its site is declared. A new code takes the place of the one before. It is
// answered once, with the line to run on the machine.
func (g *Service) HandleClusterProvisionCode(c *gin.Context) {
	var req nodeadmission.ReissueRequest
	if !g.http.DecodeOneJSON(c, maxNodeAdmissionRequestBytes, &req, true) {
		return
	}
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	issued, err := g.issueProvisionCode(c.Request.Context(), p, g.http.Actor(c), req.TTLSeconds)
	if refused := (*refuse.Refusal)(nil); errors.As(err, &refused) {
		c.JSON(refused.Status, gin.H{"error": refused.Error()})
		return
	}
	if err != nil {
		g.respondProvisionError(c, err)
		return
	}
	status := http.StatusOK
	if issued.Created {
		status = http.StatusCreated
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, issued)
}

// issueProvisionCode gives out the code of a making that waits for its machine.
func (g *Service) issueProvisionCode(
	ctx context.Context, p *rlarkv1alpha1.ClusterProvision, actor string, ttlSeconds int64,
) (nodeadmission.Issued, error) {
	var none nodeadmission.Issued
	declared := stageOf(p.Status.Stages, stageDeclare).State == rlarkv1alpha1.ClusterProvisionStageDone
	if p.Spec.Machine != nil || !declared || p.Status.Stage != stageControlPlane {
		return none, conflict("a code is given out for a machine that joins by one, while its cluster waits for it (stage " +
			stageControlPlane + "): this is " + p.Status.Stage)
	}
	// The admission stands where the cluster's agent will be.
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: p.Name}}
	_, err := g.rawClient.CoreV1().Namespaces().Create(ctx, namespace, metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return none, fmt.Errorf("make the cluster's namespace: %w", err)
	}
	facts := p.Status.Facts
	issued, refused := g.admissionService().Issue(ctx, actor, p.Name, &nodeadmission.IssueRequest{
		ClusterID: p.Name, NodeName: p.Spec.NodeName, Address: facts.TunnelAddress, TTLSeconds: ttlSeconds, Public: true,
		ControlPlane: &stationv1alpha1.NodeAdmissionControlPlane{
			Name: facts.ControlPlaneName, PodSubnet: facts.PodSubnet, ServiceSubnet: facts.ServiceSubnet,
		},
	}, map[string]string{ownership.ProvisionUID: string(p.UID)})
	if refused != nil {
		return none, refused
	}
	return issued, nil
}

// handedOver is what the machine that became the control plane by its code handed over.
func (g *Service) handedOver(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (*corev1.Secret, error) {
	secrets := g.rawClient.CoreV1().Secrets(stationidentity.ControlPlaneNamespace)
	return secrets.Get(ctx, stationidentity.ControlPlaneSecretName(p.Name), metav1.GetOptions{})
}

// awaitCodeMachine waits for the machine of the code to have become the control plane: as long as the code is open,
// and once it is redeemed for codeMachineWithin. It stops when no code is open any more, or when neither a code nor the
// management API has been there for an hour.
func (r *provisionRun) awaitCodeMachine(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	admissions := r.g.admissions(p.Name)
	for lastCode := time.Now(); ; time.Sleep(codeWait) {
		secret, err := r.g.handedOver(ctx, p)
		if err == nil {
			return r.takeControlPlane(ctx, p, secret)
		}
		var admission stationv1alpha1.NodeAdmission
		if apierrors.IsNotFound(err) {
			admission, err = typedobject.Get[stationv1alpha1.NodeAdmission](ctx, admissions, p.Spec.NodeName)
		}
		if err != nil {
			waiting, late := "waiting for a code to be given out", errors.New("no code was given out in an hour: retry, then give one out")
			if !apierrors.IsNotFound(err) {
				waiting, late = "reading the code again: "+err.Error(), fmt.Errorf("the code could not be read for an hour: %w", err)
			}
			if time.Since(lastCode) > time.Hour {
				return "", late
			}
			r.line(ctx, stageControlPlane, waiting)
			continue
		}
		lastCode = time.Now()
		waiting, err := codeProgress(&admission)
		if err != nil {
			return "", err
		}
		r.line(ctx, stageControlPlane, waiting)
	}
}

// codeProgress says what the machine of an open code is waited for to do, or why it is waited for no longer.
func codeProgress(admission *stationv1alpha1.NodeAdmission) (string, error) {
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
func (r *provisionRun) takeControlPlane(
	ctx context.Context, p *rlarkv1alpha1.ClusterProvision, secret *corev1.Secret,
) (string, error) {
	facts := &p.Status.Facts
	facts.RegistryCA = string(secret.Data[stationidentity.ControlPlaneRegistryCA])
	facts.GPUs = provisioning.CountGPUs(strings.Split(string(secret.Data[stationidentity.ControlPlaneGPUs]), "\n"))
	if err := reachAPI(ctx, facts.TunnelAddress); err != nil {
		return "", err
	}
	return fmt.Sprintf("the machine of the code is the control plane; %s; the API answers at %s:6443 through the tunnel",
		provisioning.DescribeGPUs(facts.GPUs), facts.TunnelAddress), nil
}

// forgetControlPlane deletes what the machine handed over: RLark has accounts of its own in the cluster.
func (g *Service) forgetControlPlane(ctx context.Context, cluster string) error {
	secrets := g.rawClient.CoreV1().Secrets(stationidentity.ControlPlaneNamespace)
	err := secrets.Delete(ctx, stationidentity.ControlPlaneSecretName(cluster), metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// withdrawCode takes away the admission of a making by a code, which is the making's own, and what its machine handed over.
func (g *Service) withdrawCode(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) error {
	admissions := g.admissions(p.Name)
	admission, err := admissions.Get(ctx, p.Spec.NodeName, metav1.GetOptions{})
	if err == nil && admission.GetAnnotations()[ownership.ProvisionUID] == string(p.UID) {
		err = admissions.Delete(ctx, p.Spec.NodeName, *metav1.NewPreconditionDeleteOptions(string(admission.GetUID())))
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("withdraw the code of %s: %w", p.Spec.NodeName, err)
	}
	return g.forgetControlPlane(ctx, p.Name)
}
