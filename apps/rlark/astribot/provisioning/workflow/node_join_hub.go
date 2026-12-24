package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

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
	installed, readback, err := provisioning.SendInstaller(ctx, r.g.stationBootstrap, machine, release.Registry, facts.BundleSHA256,
		func(line string) { r.line(ctx, stageBundle, line) })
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
	enrollments := r.g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(r.namespace)
	if _, err := enrollments.Patch(ctx, node, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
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
	return fmt.Sprintf("%s; status.declared document %s… (published %s after the declaration)",
		readback, hex.EncodeToString(sum[:])[:12], time.Since(declaredAt).Round(time.Second)), nil
}
