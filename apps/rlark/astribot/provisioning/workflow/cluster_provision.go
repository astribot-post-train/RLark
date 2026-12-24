package workflow

import (
	"context"
	"fmt"
	"slices"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"golang.org/x/crypto/ssh"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/retry"
)

// The stages of a cluster's making from one machine.
const (
	stagePrecheck     = "precheck"
	stageBundle       = "bundle"
	stageDeclare      = "declare"
	stageControlPlane = "control-plane"
	stageAgent        = "agent"
	stageStation      = "station"
	stageAddons       = "addons"
	stageAccept       = "accept"
)

var provisionStages = []string{stagePrecheck, stageBundle, stageDeclare, stageControlPlane, stageAgent, stageStation, stageAddons, stageAccept}

// provisionNeedsMachine is whether a retry from stage needs the machine's password again: every stage up to
// the Station's logs in to the machine, or reads the cluster's administrator credential from it.
func provisionNeedsMachine(stage string) bool {
	return slices.Index(provisionStages, stage) <= slices.Index(provisionStages, stageStation)
}

// provisionRun is one making of a cluster, recorded in its ClusterProvision.
type provisionRun struct {
	*stagedRun
	// p is the ClusterProvision as the stage that runs read it.
	p *rlarkv1alpha1.ClusterProvision
	// admin reaches the new cluster's API with its administrator's credential, read from the machine.
	admin *rest.Config
}

func (g *Service) newProvisionRun(name string, password []byte) *provisionRun {
	r := &provisionRun{stagedRun: &stagedRun{g: g, kind: "clusterProvision", name: name, runs: &g.provisions, password: password}}
	r.record = r
	return r
}

// provisionAgentID is the agent's id of a cluster: its name without the namespace prefix.
func provisionAgentID(cluster string) string {
	return strings.TrimPrefix(cluster, apis.RLarkAgentNamespacePrefix)
}

// InterruptProvisions marks every making that was running when the Gateway stopped: it stopped where it was, and
// is retried from there.
func (g *Service) InterruptProvisions(ctx context.Context) error {
	provisions, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list cluster provisions: %w", err)
	}
	for _, p := range provisions.Items {
		switch {
		case p.Status.Phase != rlarkv1alpha1.ClusterProvisionRunning:
		// A machine that joins by a code is waited for, for days if it must be; nothing of it runs in the Gateway.
		case p.Spec.Machine == nil && p.Status.Stage == stageControlPlane:
			g.newProvisionRun(p.Name, nil).start(ctx, p.Status.Stage)
		default:
			// The check Job of a making cut off while it ran holds a GPU of the new cluster, and nothing else deletes it.
			if p.Status.Stage == stageAccept {
				if err := g.kubeClient.RlinfV1alpha1().Jobs().Delete(ctx, checkJobName(p.Name), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
					return fmt.Errorf("delete the check Job of %s: %w", p.Name, err)
				}
			}
			if err := g.writeProvisionStatus(ctx, p.Name, func(status *rlarkv1alpha1.ClusterProvisionStatus) { interruptedStage(provisionBook(status)) }); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeProvisionStatus changes the status of a ClusterProvision as it is now.
func (g *Service) writeProvisionStatus(ctx context.Context, name string, change func(*rlarkv1alpha1.ClusterProvisionStatus)) error {
	client := g.kubeClient.RlinfV1alpha1().ClusterProvisions()
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		p, err := client.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		change(&p.Status)
		_, err = client.UpdateStatus(ctx, p, metav1.UpdateOptions{})
		return err
	})
}

func provisionBook(status *rlarkv1alpha1.ClusterProvisionStatus) stageBook {
	return stageBook{phase: &status.Phase, stage: &status.Stage, stages: &status.Stages}
}

// newProvisionStatus is the status of a making that has not started: every stage pending.
func newProvisionStatus() rlarkv1alpha1.ClusterProvisionStatus {
	return rlarkv1alpha1.ClusterProvisionStatus{Phase: rlarkv1alpha1.ClusterProvisionRunning, Stage: provisionStages[0], Stages: pendingStages(provisionStages)}
}

// provisionStageFuncs are the stages' work. Each returns what it read back; it records what it found or chose in
// p.Status.Facts, which is written with its stage.
var provisionStageFuncs = map[string]func(*provisionRun, context.Context, *rlarkv1alpha1.ClusterProvision) (string, error){
	stagePrecheck:     (*provisionRun).precheck,
	stageBundle:       (*provisionRun).bundle,
	stageDeclare:      (*provisionRun).declare,
	stageControlPlane: (*provisionRun).controlPlane,
	stageAgent:        (*provisionRun).agent,
	stageStation:      (*provisionRun).station,
	stageAddons:       (*provisionRun).addons,
	stageAccept:       (*provisionRun).accept,
}

func (r *provisionRun) stages() []string { return provisionStages }

func (r *provisionRun) writeStatus(ctx context.Context, withFacts bool, change func(stageBook)) error {
	return r.g.writeProvisionStatus(ctx, r.name, func(status *rlarkv1alpha1.ClusterProvisionStatus) {
		if withFacts {
			status.Facts = r.p.Status.Facts
		}
		change(provisionBook(status))
	})
}

func (r *provisionRun) read(ctx context.Context) (err error) {
	r.p, err = r.g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(ctx, r.name, metav1.GetOptions{})
	return err
}

func (r *provisionRun) runStage(ctx context.Context, stage string) (string, error) {
	return provisionStageFuncs[stage](r, ctx, r.p)
}

// dial logs in to the machine; the host must show the key it showed the first time, which the first login records.
func (r *provisionRun) dialKey(ctx context.Context, key ssh.Signer) (provisioning.Machine, error) {
	return r.g.keyDial(ctx, *r.p.Spec.Machine, r.p.Status.HostKey, key)
}

func (r *provisionRun) dial(ctx context.Context) (provisioning.Machine, error) {
	p := r.p
	machine, hostKey, err := r.g.provisionDial(ctx, *p.Spec.Machine, r.password, r.password, p.Status.HostKey, "")
	if err != nil {
		return nil, fmt.Errorf("log in to %s@%s: %w", p.Spec.Machine.User, p.Spec.Machine.Address, err)
	}
	if p.Status.HostKey == "" {
		if err := r.g.writeProvisionStatus(ctx, r.name, func(status *rlarkv1alpha1.ClusterProvisionStatus) { status.HostKey = hostKey }); err != nil {
			_ = machine.Close()
			return nil, err
		}
		p.Status.HostKey = hostKey
	}
	return machine, nil
}

// audit: a making's stages are in its own status and the Gateway's log, with no audit trail of their own.
func (r *provisionRun) audit(context.Context, string, string) {}
