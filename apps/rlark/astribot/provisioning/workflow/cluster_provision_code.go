package workflow

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// codeWait is how often the Gateway looks for the machine of a code.
var codeWait = 10 * time.Second

// HandleClusterProvisionCode answers POST /api/v1/cluster-provisions/:name/code: a code for the machine that becomes
// the new cluster's control plane, once its site is declared. A new code takes the place of the one before. It is
// answered once, with the line to run on the machine.
func (g *Service) HandleClusterProvisionCode(c *gin.Context) {
	var req stationidentity.ReissueAdmissionRequest
	if !g.http.DecodeOneJSON(c, maxNodeAdmissionRequestBytes, &req, true) {
		return
	}
	ctx := c.Request.Context()
	p, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(ctx, c.Param("name"), metav1.GetOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "get cluster provision: "+err.Error(), err)
		return
	}
	facts := p.Status.Facts
	declared := slices.ContainsFunc(p.Status.Stages, func(s rlarkv1alpha1.ClusterProvisionStage) bool {
		return s.Name == stageDeclare && s.State == rlarkv1alpha1.ClusterProvisionStageDone
	})
	if p.Spec.Machine != nil || !declared || p.Status.Stage != stageControlPlane {
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceConflict, "a code is given out for a machine that joins by one, while its cluster waits for it (stage "+stageControlPlane+"): this is "+p.Status.Stage)
		return
	}
	// The admission stands where the cluster's agent will be.
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: p.Name}}
	if _, err := g.rawClient.CoreV1().Namespaces().Create(ctx, namespace, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		g.http.RespondKubeError(c, "make the cluster's namespace: "+err.Error(), err)
		return
	}
	issued, status, refused := g.admissionService().Issue(ctx, g.http.Actor(c), p.Name, &stationidentity.IssueAdmissionRequest{
		ClusterID: p.Name, NodeName: p.Spec.NodeName, Address: facts.TunnelAddress, TTLSeconds: req.TTLSeconds, Public: true,
		ControlPlane: &stationidentity.ControlPlane{Name: facts.ControlPlaneName, PodSubnet: facts.PodSubnet, ServiceSubnet: facts.ServiceSubnet},
	}, map[string]string{ownership.ProvisionUID: string(p.UID)})
	if refused != nil {
		c.JSON(refused.Status, gin.H{"error": refused.Error()})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, issued)
}

// handedOver is what the machine that became the control plane by its code handed over.
func (g *Service) handedOver(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (*corev1.Secret, error) {
	return g.rawClient.CoreV1().Secrets(stationidentity.ControlPlaneNamespace).Get(ctx, stationidentity.ControlPlaneSecretName(p.Name), metav1.GetOptions{})
}

// awaitCodeMachine waits for the machine of the code to have become the control plane: as long as the code is open,
// and once it is redeemed as long as the machine takes. It stops when no code is open any more.
func (r *provisionRun) awaitCodeMachine(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	admissions := r.g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(p.Name)
	for noCode := time.Now(); ; time.Sleep(codeWait) {
		secret, err := r.g.handedOver(ctx, p)
		if err == nil {
			return r.takeControlPlane(ctx, p, secret)
		}
		if !apierrors.IsNotFound(err) {
			return "", err
		}
		object, err := admissions.Get(ctx, p.Spec.NodeName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			if time.Since(noCode) > time.Hour {
				return "", errors.New("no code was given out in an hour: retry, then give one out")
			}
			r.line(ctx, stageControlPlane, "waiting for a code to be given out")
			continue
		}
		if err != nil {
			return "", err
		}
		view := stationidentity.AdmissionView(object, time.Now())
		switch view.State {
		case "Expired":
			return "", errors.New("the code expired or was withdrawn before a machine redeemed it: retry, then give out another")
		case "Pending":
			r.line(ctx, stageControlPlane, "waiting for the machine to redeem the code, until "+view.ExpiresAt)
		default:
			r.line(ctx, stageControlPlane, "the machine redeemed the code at "+view.RedeemedAt+" and becomes the control plane: its output is on the machine")
		}
	}
}

// takeControlPlane records what the machine handed over, once its API is reached.
func (r *provisionRun) takeControlPlane(ctx context.Context, p *rlarkv1alpha1.ClusterProvision, secret *corev1.Secret) (string, error) {
	facts := &p.Status.Facts
	facts.RegistryCA = string(secret.Data[stationidentity.ControlPlaneRegistryCA])
	count := map[string]int32{}
	facts.GPUs = nil
	for _, model := range strings.Split(strings.TrimSpace(string(secret.Data[stationidentity.ControlPlaneGPUs])), "\n") {
		if model = strings.TrimSpace(model); model != "" {
			count[model]++
		}
	}
	for model, n := range count {
		facts.GPUs = append(facts.GPUs, rlarkv1alpha1.ClusterProvisionGPU{Model: model, Count: n})
	}
	slices.SortFunc(facts.GPUs, func(a, b rlarkv1alpha1.ClusterProvisionGPU) int { return strings.Compare(a.Model, b.Model) })
	if err := reachAPI(ctx, facts.TunnelAddress); err != nil {
		return "", err
	}
	return fmt.Sprintf("the machine of the code is the control plane; %s; the API answers at %s:6443 through the tunnel", provisioning.DescribeGPUs(facts.GPUs), facts.TunnelAddress), nil
}

// forgetControlPlane deletes what the machine handed over: RLark has accounts of its own in the cluster.
func (g *Service) forgetControlPlane(ctx context.Context, cluster string) error {
	err := g.rawClient.CoreV1().Secrets(stationidentity.ControlPlaneNamespace).Delete(ctx, stationidentity.ControlPlaneSecretName(cluster), metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// withdrawCode takes away the admission of a making by a code, which is the making's own, and what its machine handed over.
func (g *Service) withdrawCode(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) error {
	admissions := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(p.Name)
	admission, err := admissions.Get(ctx, p.Spec.NodeName, metav1.GetOptions{})
	if err == nil && admission.GetAnnotations()[ownership.ProvisionUID] == string(p.UID) {
		uid := admission.GetUID()
		err = admissions.Delete(ctx, p.Spec.NodeName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("withdraw the code of %s: %w", p.Spec.NodeName, err)
	}
	return g.forgetControlPlane(ctx, p.Name)
}
