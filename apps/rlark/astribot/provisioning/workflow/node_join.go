package workflow

import (
	"context"
	"fmt"
	"slices"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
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

// joinStageFuncs are the stages' work. Each returns what it read back, or skipped with why it had nothing to do; it
// records what it found or chose in the Status.Facts of the run's NodeJoin, which is written with its stage.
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

// NodeJoinRequest retries a join from the stage it stopped at, or clears it. User, when given, is the account to log
// in with from now on; MachineGone (clear) says the machine is not there to be put back.
type NodeJoinRequest struct {
	Password     string `json:"password"`
	SudoPassword string `json:"sudo_password,omitempty"`
	User         string `json:"user"`
	MachineGone  bool   `json:"machine_gone"`
}

// RetryNodeJoin goes on with a join that stopped, from its stage.
func (g *Service) RetryNodeJoin(
	ctx context.Context, j *rlarkv1alpha1.NodeJoin, namespace string, request NodeJoinRequest,
) (*rlarkv1alpha1.NodeJoin, error) {
	if j.Annotations[nodeJoinCleanupAnnotation] != "" {
		return nil, refuse.Conflict("the SSH join is being cleared; retry cleanup")
	}
	run := g.newNodeJoinRun(j.Name, namespace, request.Password, request.SudoPassword)
	return resume(ctx, run.stagedRun, "the join of "+j.Spec.NodeName, j.Status.StagedRunStatus,
		j, &j.Spec.Machine.User, request.User, g.kubeClient.RlinfV1alpha1().NodeJoins().Update)
}

func NodeJoinName(cluster, node string) string { return cluster + "." + node }

// writeJoinStatus changes the status of a NodeJoin as it is now.
func (g *Service) writeJoinStatus(ctx context.Context, name string, change func(*rlarkv1alpha1.NodeJoinStatus)) error {
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	return changeObject(ctx, name, client.Get, client.UpdateStatus, func(j *rlarkv1alpha1.NodeJoin) error {
		if j.Annotations[nodeJoinCleanupAnnotation] != "" {
			return admissionCleanupConflict(j, "the SSH join is being cleared; retry cleanup")
		}
		change(&j.Status)
		return nil
	})
}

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
		interrupt := func(status *rlarkv1alpha1.NodeJoinStatus) { interruptedStage(&status.StagedRunStatus) }
		if err := g.writeJoinStatus(ctx, j.Name, interrupt); err != nil {
			return err
		}
	}
	return nil
}

func (r *nodeJoinRun) writeStatus(ctx context.Context, withFacts bool, change func(*rlarkv1alpha1.StagedRunStatus)) error {
	return r.g.writeJoinStatus(ctx, r.name, func(status *rlarkv1alpha1.NodeJoinStatus) {
		if withFacts {
			status.Facts = r.j.Status.Facts
		}
		change(&status.StagedRunStatus)
	})
}

// saveFacts writes the facts of the stage that runs, before its end.
func (r *nodeJoinRun) saveFacts(ctx context.Context) error {
	return r.writeStatus(ctx, true, func(*rlarkv1alpha1.StagedRunStatus) {})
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
