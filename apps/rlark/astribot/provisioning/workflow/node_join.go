package workflow

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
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

var joinStages = []string{stagePrecheck, stageBundle, stageDeclare, stageTunnel, stageInstall, stageNodeReady, stageStation, stageGPU}

const (
	// joinDiskFloor is the free space /var/lib needs for the installer and a node's images.
	joinDiskFloor = 20 << 30
	// joinKeptFor is how long a join that succeeded is listed.
	joinKeptFor = 7 * 24 * time.Hour
)

// joinStageFuncs are the stages' work. Each returns what it read back, or skipped with why it had nothing to do; it
// records what it found or chose in j.Status.Facts, which is written with its stage.
var joinStageFuncs = map[string]func(*nodeJoinRun, context.Context, *rlarkv1alpha1.NodeJoin) (string, error){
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

func (g *Service) newNodeJoinRun(name, namespace string, password, sudoPassword []byte, machine provisioning.Machine) *nodeJoinRun {
	r := &nodeJoinRun{namespace: namespace, stagedRun: &stagedRun{
		g: g, kind: "nodeJoin", name: name, runs: &g.nodeJoins, password: password, sudoPassword: sudoPassword, machine: machine,
	}}
	r.record = r
	return r
}

func NodeJoinName(cluster, node string) string { return cluster + "." + node }

// newJoinStatus is the status of a join that has not started: every stage pending.
func newJoinStatus(hostKey string) rlarkv1alpha1.NodeJoinStatus {
	return rlarkv1alpha1.NodeJoinStatus{
		Phase: rlarkv1alpha1.ClusterProvisionRunning, Stage: joinStages[0], HostKey: hostKey, Stages: pendingStages(joinStages),
	}
}

// writeJoinStatus changes the status of a NodeJoin as it is now.
func (g *Service) writeJoinStatus(ctx context.Context, name string, change func(*rlarkv1alpha1.NodeJoinStatus)) error {
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		j, err := client.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if j.Annotations[nodeJoinCleanupAnnotation] != "" {
			return admissionCleanupConflict(j, "the SSH join is being cleared; retry cleanup")
		}
		change(&j.Status)
		_, err = client.UpdateStatus(ctx, j, metav1.UpdateOptions{})
		return err
	})
}

func joinBook(status *rlarkv1alpha1.NodeJoinStatus) stageBook {
	return stageBook{phase: &status.Phase, stage: &status.Stage, stages: status.Stages}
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
		interrupt := func(status *rlarkv1alpha1.NodeJoinStatus) { interruptedStage(joinBook(status)) }
		if err := g.writeJoinStatus(ctx, j.Name, interrupt); err != nil {
			return err
		}
	}
	return nil
}

func (r *nodeJoinRun) stages() []string { return joinStages }

func (r *nodeJoinRun) writeStatus(ctx context.Context, withFacts bool, change func(stageBook)) error {
	return r.g.writeJoinStatus(ctx, r.name, func(status *rlarkv1alpha1.NodeJoinStatus) {
		if withFacts {
			status.Facts = r.j.Status.Facts
		}
		change(joinBook(status))
	})
}

// saveFacts writes the facts of the stage that runs, before its end.
func (r *nodeJoinRun) saveFacts(ctx context.Context) error {
	return r.writeStatus(ctx, true, func(stageBook) {})
}

func (r *nodeJoinRun) read(ctx context.Context) (err error) {
	r.j, err = r.g.kubeClient.RlinfV1alpha1().NodeJoins().Get(ctx, r.name, metav1.GetOptions{})
	return err
}

func (r *nodeJoinRun) runStage(ctx context.Context, stage string) (string, error) {
	return joinStageFuncs[stage](r, ctx, r.j)
}

func (r *nodeJoinRun) dial(ctx context.Context) (provisioning.Machine, error) {
	machine, _, err := r.g.dialNodeJoinMachine(ctx, r.j, r.password, r.sudoPassword)
	if err != nil {
		return nil, fmt.Errorf("log in to %s@%s: %w", r.j.Spec.Machine.User, r.j.Spec.Machine.Address, err)
	}
	return machine, nil
}

func (r *nodeJoinRun) dialKey(ctx context.Context, key ssh.Signer) (provisioning.Machine, error) {
	return r.g.keyDial(ctx, joinMachine(r.j), joinHostKey(r.j), key)
}

func (r *nodeJoinRun) audit(ctx context.Context, stage, state string) {
	j := r.j
	log.FromContext(ctx).WithName("audit").Info("node admission", "action", "ssh-join", "actor", j.Spec.RequestedBy,
		"cluster", j.Spec.ClusterID, "node", j.Spec.NodeName, "stage", stage, "state", state)
}

// joinMachine is the NodeJoin's machine as a login takes it.
func joinMachine(j *rlarkv1alpha1.NodeJoin) rlarkv1alpha1.ClusterProvisionMachine {
	return rlarkv1alpha1.ClusterProvisionMachine{Address: j.Spec.Machine.Address, Port: j.Spec.Machine.Port, User: j.Spec.Machine.User}
}

// joinLogin is the account and address the join logs in to.
func joinLogin(j *rlarkv1alpha1.NodeJoin) string {
	return j.Spec.Machine.User + "@" + net.JoinHostPort(j.Spec.Machine.Address, strconv.Itoa(int(j.Spec.Machine.Port)))
}

// addTiming records when one step of the join was seen, once.
func addTiming(facts *rlarkv1alpha1.NodeJoinFacts, event string, at time.Time) {
	if !slices.ContainsFunc(facts.Timings, func(t rlarkv1alpha1.NodeJoinTiming) bool { return t.Event == event }) {
		facts.Timings = append(facts.Timings, rlarkv1alpha1.NodeJoinTiming{Event: event, At: metav1.NewTime(at)})
	}
}
