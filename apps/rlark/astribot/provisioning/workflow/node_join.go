package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"golang.org/x/crypto/ssh"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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
	return rlarkv1alpha1.NodeJoinStatus{Phase: rlarkv1alpha1.ClusterProvisionRunning, Stage: joinStages[0], HostKey: hostKey, Stages: pendingStages(joinStages)}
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
		if err := g.writeJoinStatus(ctx, j.Name, func(status *rlarkv1alpha1.NodeJoinStatus) { interruptedStage(joinBook(status)) }); err != nil {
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

// joinTunnelEndpoint is where other sites dial the machine's tunnel: the one given, or its address at port 51820.
func joinTunnelEndpoint(j *rlarkv1alpha1.NodeJoin) (string, error) {
	endpoint := j.Spec.Machine.TunnelEndpoint
	if endpoint == "" {
		endpoint = net.JoinHostPort(j.Spec.Machine.Address, strconv.Itoa(provisioning.TunnelPort))
	}
	if !provisioning.ValidTunnelEndpoint(endpoint) {
		return "", fmt.Errorf("the machine joins through its own tunnel and %s is no IPv4 ip:port: a machine logged in to by host name needs a tunnel endpoint", endpoint)
	}
	return endpoint, nil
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

func (r *nodeJoinRun) precheck(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	read, readback, err := provisioning.ReadMachine(ctx, machine, joinDiskFloor)
	facts := &j.Status.Facts
	facts.OS, facts.Kernel, facts.GPUs, facts.DiskFree, facts.PrivateAddress = read.OS, read.Kernel, read.GPUs, read.DiskFree, read.PrivateAddress
	facts.BundleSHA256, facts.PublicKey = read.BundleSHA256, read.PublicKey
	login := fmt.Sprintf("%s, host key %s; node %s", joinLogin(j), j.Status.HostKey, j.Spec.NodeName)
	if err != nil {
		return login + "; " + readback, err
	}
	cluster, node := j.Spec.ClusterID, j.Spec.NodeName
	if taken, err := r.g.nodeNameTaken(ctx, node); err != nil {
		return login, err
	} else if taken != nil && taken.cluster != cluster {
		return login, fmt.Errorf("a node named %s is already %s: choose another node name", node, taken)
	}
	want, err := r.g.stationBootstrap.BundleDigest(ctx)
	if err != nil {
		return login, fmt.Errorf("read the installer's sha256 from Station API: %w", err)
	}
	bundle := "no installer on the machine"
	switch {
	case facts.BundleSHA256 == want:
		bundle = "installer sha " + provisioning.ShortDigest(want) + "… (the same as Station API's)"
	case facts.BundleSHA256 != "":
		bundle = "installer sha " + provisioning.ShortDigest(facts.BundleSHA256) + "… (Station API's is " + provisioning.ShortDigest(want) + "…)"
	}
	route, err := r.joinRoute(ctx, machine, j)
	if err != nil {
		return login + "; " + route, err
	}
	return strings.Join([]string{login, readback, bundle, route}, "; "), nil
}

// joinRoute finds how the machine reaches Station API, and records it in the join's facts: through its own tunnel
// already up (declared with the key it has), directly, or through a tunnel the join is to build.
func (r *nodeJoinRun) joinRoute(ctx context.Context, machine provisioning.Machine, j *rlarkv1alpha1.NodeJoin) (string, error) {
	network, err := r.g.siteNetwork(ctx)
	if err != nil {
		return "", err
	}
	// The address the code's line will redeem through (joinCommand): the tunnel's, for a machine declared with its
	// key; else the bootstrap address.
	declared, _ := provisioning.DeclaredNode(network, j.Spec.ClusterID, j.Spec.NodeName)
	address := r.g.stationBootstrap.Address()
	if declared.PublicKey != "" {
		address = r.g.stationBootstrap.TunnelAddress()
	}
	out, err := machine.Run(ctx, stationReachScript(address, "probe_reach"), nil, nil)
	reached := err == nil && provisioning.OutputValues(out)["reached"] == "yes"
	facts := &j.Status.Facts
	route := "Station API " + address
	switch {
	case declared.PublicKey != "" && reached && declared.PublicKey == facts.PublicKey:
		facts.Route = rlarkv1alpha1.NodeJoinRouteTunnelUp
		return route + " reached through the machine's tunnel → the tunnel is not rebuilt", nil
	// A tunnel endpoint given with the join says others dial the machine there (a router forwarding to it): it joins
	// as a hub even when it reaches Station API directly.
	case declared.PublicKey == "" && reached && j.Spec.Machine.TunnelEndpoint == "":
		facts.Route = rlarkv1alpha1.NodeJoinRouteDirect
		return route + " reached directly → no tunnel needed", nil
	}
	facts.Route = rlarkv1alpha1.NodeJoinRouteTunnel
	why := " unreachable"
	switch {
	case reached && declared.PublicKey != "":
		why = " reached, but the machine is declared with another tunnel key"
	case reached:
		why = " reached directly, but a tunnel endpoint was given"
	}
	_, err = joinTunnelEndpoint(j)
	return route + why + " → the machine's own tunnel first", err
}

// routeSkip is the reason a stage of the tunnel has nothing to do on a machine of route.
func routeSkip(route rlarkv1alpha1.NodeJoinRoute) error {
	if route == rlarkv1alpha1.NodeJoinRouteDirect {
		return skipped("the machine reaches Station API directly and needs no tunnel")
	}
	if route == rlarkv1alpha1.NodeJoinRouteTunnelUp {
		return skipped("the machine's tunnel is up, with the key declared for it")
	}
	return nil
}

func (r *nodeJoinRun) bundle(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	if err := routeSkip(j.Status.Facts.Route); err != nil {
		return "", err
	}
	release, err := r.g.currentRelease(ctx)
	if err != nil {
		return "", err
	}
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	facts := &j.Status.Facts
	installed, readback, err := provisioning.SendInstaller(ctx, r.g.stationBootstrap, machine, release.Registry, facts.BundleSHA256, func(line string) { r.line(ctx, stageBundle, line) })
	facts.BundleSHA256, facts.PublicKey = installed.SHA256, installed.PublicKey
	return readback, err
}

// retireEarlierRecord retires a record of the node's name that is still enrolled (a machine whose cluster was deleted
// with it, this very machine included): it would take the declared document as its answer, and status.declared never
// hold it. The join installs the machine again: retired, the record is the machine's once it enrolls.
func (r *nodeJoinRun) retireEarlierRecord(ctx context.Context, node string) error {
	enrollment, err := r.g.networkEnrollment(ctx, r.namespace, node)
	if err != nil || enrollment == nil || enrollment.Spec.Retired {
		return err
	}
	patch := fmt.Sprintf(`{"metadata":{"resourceVersion":%q},"spec":{"retired":true}}`, enrollment.ResourceVersion)
	if _, err := r.g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(r.namespace).Patch(ctx, node, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("retire the earlier record of %s: %w", node, err)
	}
	r.line(ctx, stageDeclare, "retired the earlier record of "+node+" (key "+enrollment.Spec.PublicKey+")")
	return nil
}

func (r *nodeJoinRun) declare(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	if err := routeSkip(j.Status.Facts.Route); err != nil {
		return "", err
	}
	facts := &j.Status.Facts
	endpoint, err := joinTunnelEndpoint(j)
	if err != nil {
		return "", err
	}
	cluster, node := j.Spec.ClusterID, j.Spec.NodeName
	if err := r.retireEarlierRecord(ctx, node); err != nil {
		return "", err
	}
	address, generation, err := r.g.declareHub(ctx, cluster, node, facts.PrivateAddress, facts.PublicKey, endpoint)
	if err != nil {
		return "", fmt.Errorf("declare the machine in the SiteNetwork: %w", err)
	}
	declaredAt := time.Now()
	facts.TunnelAddress, facts.DeclaredHub, facts.DeclaredGeneration = address, true, generation
	addTiming(facts, "hub declared", declaredAt)
	// Written before the wait: a join cut off there and cleared takes its declaration out again.
	if err := r.saveFacts(ctx); err != nil {
		return "", fmt.Errorf("record the hub declaration: %w", err)
	}
	network, err := r.g.siteNetwork(ctx)
	if err != nil {
		return "", err
	}
	readback := fmt.Sprintf("hub of site %s, tunnel address %s, endpoint %s", provisioning.SiteOf(network, cluster), address, endpoint)
	document, err := r.g.declaredDocument(ctx, cluster, node, generation,
		fmt.Sprintf("station-controller published no tunnel document for %s in SiteNetwork status.declared within 2 min (generation %d)", node, generation))
	if err != nil {
		return readback, err
	}
	addTiming(facts, "status.declared", time.Now())
	sum := sha256.Sum256([]byte(document))
	return fmt.Sprintf("%s; status.declared document %s… (published %s after the declaration)", readback, hex.EncodeToString(sum[:])[:12], time.Since(declaredAt).Round(time.Second)), nil
}

// joinWaitStep is how often the stages that wait for the management plane look again.
var joinWaitStep = 5 * time.Second

func (r *nodeJoinRun) nodeReady(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	phase, readback := "", ""
	err := await(5*time.Minute, func() string {
		return fmt.Sprintf("node %s is not Ready/Online after 5 min (phase %q): see its kubelet and node-agent", j.Spec.NodeName, phase)
	}, func() (bool, error) {
		node, err := r.g.kubeClient.RlinfV1alpha1().Nodes(j.Spec.ClusterID).Get(ctx, j.Spec.NodeName, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		if uid := j.Annotations[nodeJoinNodeUID]; uid != "" && node.Status.KubernetesNodeUID != "" && string(node.Status.KubernetesNodeUID) != uid {
			return true, fmt.Errorf("the joined Node UID changed")
		}
		phase = string(node.Status.Phase)
		capacity := node.Status.Capacity
		readback = fmt.Sprintf("Ready, %s; %s, kernel %s; %s CPU / %s memory", phase, node.Status.NodeInfo.OperatingSystem, node.Status.NodeInfo.KernelVersion,
			capacity.Cpu().String(), capacity.Memory().String())
		ready := slices.ContainsFunc(node.Status.Conditions, func(c metav1.Condition) bool {
			return c.Type == rlarkv1alpha1.ConditionTypeReady && c.Status == metav1.ConditionTrue
		})
		return ready && node.Status.Phase == rlarkv1alpha1.NodeOnline, nil
	})
	if err != nil {
		return "", err
	}
	return readback, nil
}

func (r *nodeJoinRun) station(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	node := j.Spec.NodeName
	var phase stationv1alpha1.NetworkEnrollmentPhase
	address, state := "", ""
	if err := await(3*time.Minute, func() string {
		return fmt.Sprintf("after 3 min the network enrollment is %q and the admission %q (see station-agent's log on the node)", phase, state)
	}, func() (bool, error) {
		enrollment, err := r.g.networkEnrollment(ctx, r.namespace, node)
		if err != nil {
			return false, err
		}
		if enrollment != nil {
			phase, address = enrollment.Status.Phase, enrollment.Status.Address
		}
		admission, err := r.g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(r.namespace).Get(ctx, node, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		state = stationidentity.AdmissionView(admission, time.Now()).State
		return phase == stationv1alpha1.NetworkEnrollmentEnrolled && state == "Joined", nil
	}); err != nil {
		return "", err
	}
	return fmt.Sprintf("Enrolled %s; admission Joined", address), nil
}

func (r *nodeJoinRun) gpu(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	facts := j.Status.Facts
	if len(facts.GPUs) == 0 {
		return "", skipped("the precheck saw no NVIDIA GPU")
	}
	cluster, node := j.Spec.ClusterID, j.Spec.NodeName
	if _, err := r.g.kubeClient.RlinfV1alpha1().Addons(cluster).Get(ctx, "nvidia-gpu", metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return "", fmt.Errorf("cluster %s has no nvidia-gpu addon: install it on the cluster, then retry", cluster)
	} else if err != nil {
		return "", err
	}
	if err := r.g.markGPUNode(ctx, cluster, node, facts.GPUs); err != nil {
		return "", err
	}
	got, err := r.g.nodeGPUs(ctx, cluster, node, facts.GPUs)
	if err != nil {
		return fmt.Sprintf("%s=nvidia; %d nvidia.com/gpu", acceleratorLabel, got), err
	}
	return fmt.Sprintf("%s=nvidia; %d nvidia.com/gpu allocatable (%s)", acceleratorLabel, got, provisioning.DescribeGPUs(facts.GPUs)), nil
}
