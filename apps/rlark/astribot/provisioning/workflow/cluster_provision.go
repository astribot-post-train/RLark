package workflow

import (
	"context"
	"fmt"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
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

var provisionStages = []string{
	stagePrecheck, stageBundle, stageDeclare, stageControlPlane, stageAgent, stageStation, stageAddons, stageAccept,
}

// provisionRun is one making of a cluster, recorded in its ClusterProvision.
type provisionRun struct {
	*stagedRun
	// p is the ClusterProvision as the stage that runs read it.
	p *rlarkv1alpha1.ClusterProvision
	// admin reaches the new cluster's API with its administrator's credential, read from the machine.
	admin *rest.Config
}

func (g *Service) newProvisionRun(name, password string) *provisionRun {
	r := &provisionRun{stagedRun: &stagedRun{
		g: g, kind: "clusterProvision", name: name, stages: provisionStages, runs: &g.provisions, password: []byte(password),
	}}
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
		if p.Status.Phase != rlarkv1alpha1.ClusterProvisionRunning {
			continue
		}
		// A machine that joins by a code is waited for, for days if it must be; nothing of it runs in the Gateway.
		if p.Spec.Machine == nil && p.Status.Stage == stageControlPlane {
			g.newProvisionRun(p.Name, "").start(ctx, p.Status.Stage)
			continue
		}
		// The check Job of a making cut off while it ran holds a GPU of the new cluster, and nothing else deletes it.
		if p.Status.Stage == stageAccept {
			jobs := g.kubeClient.RlinfV1alpha1().Jobs()
			if err := client.IgnoreNotFound(jobs.Delete(ctx, checkJobName(p.Name), metav1.DeleteOptions{})); err != nil {
				return fmt.Errorf("delete the check Job of %s: %w", p.Name, err)
			}
		}
		if err := g.newProvisionRun(p.Name, "").writeStatus(ctx, false, interruptedStage); err != nil {
			return err
		}
	}
	return nil
}

// RetryClusterProvision lets a making that stopped go on from its stage, or says why it does not.
func (g *Service) RetryClusterProvision(
	ctx context.Context, p *rlarkv1alpha1.ClusterProvision, request StoppedRunRequest,
) (*rlarkv1alpha1.ClusterProvision, error) {
	what := "the making of " + p.Name
	err := retryRefusal(what, p.Status.StagedRunStatus, provisionStages)
	if err == nil && p.Spec.Machine != nil {
		p, err = changeAccount(ctx, p, &p.Spec.Machine.User, request.User, g.kubeClient.RlinfV1alpha1().ClusterProvisions().Update)
	}
	if err == nil && !g.newProvisionRun(p.Name, request.Password).start(ctx, p.Status.Stage) {
		err = refuse.Conflict(what + " is running")
	}
	return p, err
}

// firstMachine is what a making does another way when RLark logs in to its machine (sshMachine) than when the machine joins
// by a code (codeMachine).
type firstMachine interface {
	declare(ctx context.Context) (string, error)
	controlPlane(ctx context.Context) (string, error)
	// adminConf is the administrator's kubeconfig of the cluster.
	adminConf(ctx context.Context) ([]byte, error)
	giveStorage(ctx context.Context) (string, error)
	// putBack undoes what the stages did on the machine; reached: the control-plane stage had begun there.
	putBack(ctx context.Context, reached bool, steps *clearSteps) error
}

func (r *provisionRun) first() firstMachine {
	if r.p.Spec.Machine == nil {
		return codeMachine{r}
	}
	return sshMachine{r}
}

type provisionStageFunc = func(*provisionRun, context.Context) (string, error)

// onReservedCluster is the work of a stage after agent, which reserved the Cluster: it goes on with that one alone.
func onReservedCluster(work provisionStageFunc) provisionStageFunc {
	return func(r *provisionRun, ctx context.Context) (string, error) {
		if err := r.g.checkProvisionCluster(ctx, r.p); err != nil {
			return "", err
		}
		return work(r, ctx)
	}
}

// provisionStageFuncs are the stages' work. Each returns what it read back; it records what it found or chose in
// the Status.Facts of the run's ClusterProvision, which is written with its stage.
var provisionStageFuncs = map[string]provisionStageFunc{
	stagePrecheck:     (*provisionRun).precheck,
	stageBundle:       (*provisionRun).bundle,
	stageDeclare:      func(r *provisionRun, ctx context.Context) (string, error) { return r.first().declare(ctx) },
	stageControlPlane: func(r *provisionRun, ctx context.Context) (string, error) { return r.first().controlPlane(ctx) },
	stageAgent:        (*provisionRun).agent,
	stageStation:      onReservedCluster((*provisionRun).station),
	stageAddons:       onReservedCluster((*provisionRun).addons),
	stageAccept:       onReservedCluster((*provisionRun).accept),
}

func (r *provisionRun) writeStatus(ctx context.Context, withFacts bool, change func(*rlarkv1alpha1.StagedRunStatus)) error {
	client := r.g.kubeClient.RlinfV1alpha1().ClusterProvisions()
	return changeObject(ctx, r.name, client.Get, client.UpdateStatus, func(p *rlarkv1alpha1.ClusterProvision) error {
		if withFacts {
			p.Status.Facts = r.p.Status.Facts
		}
		change(&p.Status.StagedRunStatus)
		return nil
	})
}

func (r *provisionRun) read(ctx context.Context) (err error) {
	r.p, err = r.g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(ctx, r.name, metav1.GetOptions{})
	return err
}

func (r *provisionRun) runStage(ctx context.Context, stage string) (string, error) {
	return provisionStageFuncs[stage](r, ctx)
}

// audit does nothing: a making is no admission.
func (r *provisionRun) audit(context.Context, string, rlarkv1alpha1.ClusterProvisionStageState) {}

// login is that of the making's machine, which must show the host key it showed the first time.
func (r *provisionRun) login() provisioning.Login {
	return provisioning.Login{Machine: r.p.Spec.Machine.SSHMachine, HostKey: r.p.Status.HostKey}
}

// dial logs in to the machine; the first login records the host key it shows.
func (r *provisionRun) dial(ctx context.Context) (provisioning.Machine, error) {
	p, login := r.p, r.login()
	login.Password, login.SudoPassword = r.password, r.password
	machine, hostKey, err := r.g.provisionDial(ctx, login)
	if err != nil {
		return nil, fmt.Errorf("log in to %s@%s: %w", p.Spec.Machine.User, p.Spec.Machine.Address, err)
	}
	if p.Status.HostKey == "" {
		pin := func(status *rlarkv1alpha1.StagedRunStatus) { status.HostKey = hostKey }
		if err := r.writeStatus(ctx, false, pin); err != nil {
			_ = machine.Close()
			return nil, err
		}
		p.Status.HostKey = hostKey
	}
	return machine, nil
}
