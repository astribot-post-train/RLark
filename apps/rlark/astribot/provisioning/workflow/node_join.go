package workflow

import (
	"context"
	"fmt"
	"slices"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A machine is joined to a cluster over SSH in stages, as a cluster is made (staged_run.go). The stages that a machine
// which reaches Station API does not need (the installer sent ahead, its declaration as a hub, its own tunnel) are
// Skipped, with the reason.
const (
	stageTunnel    = "tunnel"
	stageInstall   = "install"
	stageNodeReady = "node-ready"
	stageGPU       = "gpu"
)

var joinStages = []string{
	stagePrecheck, stageBundle, stageDeclare, stageTunnel, stageInstall, stageNodeReady, stageStation, stageGPU,
}

// joinDiskFloor is the free space /var/lib needs for the installer and a node's images.
const joinDiskFloor = 20 << 30

// joinStageFuncs are the stages' work, as provisionStageFuncs; one that has nothing to do returns skipped with why.
var joinStageFuncs = map[string]func(*nodeJoinRun, context.Context) (string, error){
	stagePrecheck:  (*nodeJoinRun).precheck,
	stageBundle:    (*nodeJoinRun).bundle,
	stageDeclare:   (*nodeJoinRun).declare,
	stageTunnel:    (*nodeJoinRun).tunnel,
	stageInstall:   (*nodeJoinRun).install,
	stageNodeReady: (*nodeJoinRun).nodeReady,
	stageStation:   (*nodeJoinRun).station,
	stageGPU:       (*nodeJoinRun).gpu,
}

// nodeJoinRun is one join of a machine, recorded in its NodeJoin.
type nodeJoinRun struct {
	*stagedRun
	namespace string
	// j is the NodeJoin as the stage that runs read it.
	j *rlarkv1alpha1.NodeJoin
}

func (g *Service) newNodeJoinRun(name, namespace, password, sudoPassword string) *nodeJoinRun {
	r := &nodeJoinRun{namespace: namespace, stagedRun: &stagedRun{
		g: g, kind: "nodeJoin", name: name, stages: joinStages, runs: &g.nodeJoins,
		password: []byte(password), sudoPassword: []byte(sudoPassword),
	}}
	r.record = r
	return r
}

func NodeJoinName(cluster, node string) string { return cluster + "." + node }

// InterruptNodeJoins marks every join that was running when the Gateway stopped: it stopped where it was, and is
// retried from there. A unit rlark-join still running on the machine is followed again by the retry.
func (g *Service) InterruptNodeJoins(ctx context.Context) error {
	joins, err := g.kubeClient.RlinfV1alpha1().NodeJoins().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list node joins: %w", err)
	}
	for _, j := range joins.Items {
		if j.Status.Phase != rlarkv1alpha1.ClusterProvisionRunning {
			continue
		}
		if err := g.newNodeJoinRun(j.Name, "", "", "").writeStatus(ctx, false, interruptedStage); err != nil {
			return err
		}
	}
	return nil
}

// joinRetryRefusal is why the join does not go on from its stage, if it does not.
func joinRetryRefusal(j *rlarkv1alpha1.NodeJoin) error {
	if j.Annotations[nodeJoinCleanupAnnotation] != "" {
		return conflict("the SSH join is being cleared; retry cleanup")
	}
	return retryRefusal("the join of "+j.Spec.NodeName, j.Status.Phase, j.Status.Stage, joinStages)
}

// retryNodeJoin lets a join that joinRetryRefusal does not refuse go on from its stage.
func (g *Service) retryNodeJoin(
	ctx context.Context, j *rlarkv1alpha1.NodeJoin, namespace string, request stoppedRunRequest,
) (*rlarkv1alpha1.NodeJoin, error) {
	j, err := changeAccount(ctx, j, &j.Spec.Machine.User, request.User, g.kubeClient.RlinfV1alpha1().NodeJoins().Update)
	if err == nil && !g.newNodeJoinRun(j.Name, namespace, request.Password, request.SudoPassword).start(ctx, j.Status.Stage) {
		err = conflict("the join of " + j.Spec.NodeName + " is running")
	}
	return j, err
}

func (r *nodeJoinRun) writeStatus(ctx context.Context, withFacts bool, change func(*rlarkv1alpha1.StagedRunStatus)) error {
	client := r.g.kubeClient.RlinfV1alpha1().NodeJoins()
	return changeObject(ctx, r.name, client.Get, client.UpdateStatus, func(j *rlarkv1alpha1.NodeJoin) error {
		if j.Annotations[nodeJoinCleanupAnnotation] != "" {
			return admissionCleanupConflict(j, "the SSH join is being cleared; retry cleanup")
		}
		if withFacts {
			j.Status.Facts = r.j.Status.Facts
		}
		change(&j.Status.StagedRunStatus)
		return nil
	})
}

func (r *nodeJoinRun) read(ctx context.Context) (err error) {
	r.j, err = r.g.kubeClient.RlinfV1alpha1().NodeJoins().Get(ctx, r.name, metav1.GetOptions{})
	return err
}

func (r *nodeJoinRun) runStage(ctx context.Context, stage string) (string, error) {
	return joinStageFuncs[stage](r, ctx)
}

func (r *nodeJoinRun) dial(ctx context.Context) (provisioning.Machine, error) {
	machine, _, err := r.g.dialJoinMachine(ctx, joinLoginOf(r.j), r.password, r.sudoPassword)
	if err != nil {
		return nil, fmt.Errorf("log in to %s@%s: %w", r.j.Spec.Machine.User, r.j.Spec.Machine.Address, err)
	}
	return machine, nil
}

func (r *nodeJoinRun) login() provisioning.Login { return joinLoginOf(r.j).Login }

func (r *nodeJoinRun) audit(ctx context.Context, stage string, state rlarkv1alpha1.ClusterProvisionStageState) {
	j := r.j
	log.FromContext(ctx).WithName("audit").Info("node admission", "action", "ssh-join", "actor", j.Spec.RequestedBy,
		"cluster", j.Spec.ClusterID, "node", j.Spec.NodeName, "stage", stage, "state", string(state))
}

// addTiming records when one step of the join was seen, once.
func addTiming(timings *[]rlarkv1alpha1.NodeJoinTiming, event string, at time.Time) {
	if !slices.ContainsFunc(*timings, func(t rlarkv1alpha1.NodeJoinTiming) bool { return t.Event == event }) {
		*timings = append(*timings, rlarkv1alpha1.NodeJoinTiming{Event: event, At: metav1.NewTime(at)})
	}
}
