package workflow

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// joinTunnelEndpoint is where other sites dial the machine's tunnel. The precheck refuses a join through a tunnel whose
// endpoint is not valid (joinRoute).
func joinTunnelEndpoint(j *rlarkv1alpha1.NodeJoin) string {
	return provisioning.TunnelEndpoint(j.Spec.Machine.TunnelEndpoint, j.Spec.Machine.Address)
}

func (r *nodeJoinRun) bundle(ctx context.Context) (string, error) {
	facts := &r.j.Status.Facts
	if err := routeSkip(facts.Route); err != nil {
		return "", err
	}
	installed, readback, err := r.sendInstaller(ctx, provisioning.InstalledBundle{SHA256: facts.BundleSHA256, PublicKey: facts.PublicKey})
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

func (r *nodeJoinRun) declare(ctx context.Context) (string, error) {
	facts := &r.j.Status.Facts
	if err := routeSkip(facts.Route); err != nil {
		return "", err
	}
	endpoint := joinTunnelEndpoint(r.j)
	cluster, node := r.j.Spec.ClusterID, r.j.Spec.NodeName
	if err := r.retireEarlierRecord(ctx, node); err != nil {
		return "", err
	}
	address, generation, err := r.g.declareHub(ctx, provisioning.Hub{
		Cluster: cluster, Node: node, PrivateAddress: facts.PrivateAddress, PublicKey: facts.PublicKey, Endpoint: endpoint,
	})
	if err != nil {
		return "", fmt.Errorf("declare the machine in the SiteNetwork: %w", err)
	}
	declaredAt := time.Now()
	facts.TunnelAddress, facts.DeclaredHub, facts.DeclaredGeneration = address, true, generation
	addTiming(&facts.Timings, "hub declared", declaredAt)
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
		fmt.Sprintf("station-controller published no tunnel document for %s in SiteNetwork status.declared "+
			"within 2 min (generation %d)", node, generation))
	if err != nil {
		return readback, err
	}
	addTiming(&facts.Timings, "status.declared", time.Now())
	sum := sha256.Sum256([]byte(document))
	return fmt.Sprintf("%s; status.declared document %x… (published %s after the declaration)",
		readback, sum[:6], time.Since(declaredAt).Round(time.Second)), nil
}

// declareHub declares a machine of a cluster's site as a hub, at a tunnel address of its own (the one it has, or the
// lowest free), and answers that address and the SiteNetwork's generation that holds the declaration.
func (g *Service) declareHub(ctx context.Context, hub provisioning.Hub) (string, int64, error) {
	admitted, err := g.admissionAddresses(ctx)
	if err != nil {
		return "", 0, err
	}
	generation, err := g.editSiteNetwork(ctx, func(network *stationv1alpha1.SiteNetwork) error {
		if provisioning.SiteOf(network, hub.Cluster) == "" {
			return fmt.Errorf("no site of the SiteNetwork has the cluster %s", hub.Cluster)
		}
		declared, _ := provisioning.DeclaredNode(network, hub.Cluster, hub.Node)
		if hub.TunnelAddress = declared.Address; hub.TunnelAddress == "" {
			if hub.TunnelAddress, err = provisioning.AllocateAddress(network, admitted); err != nil {
				return err
			}
		}
		provisioning.DeclareHub(network, hub)
		return nil
	})
	return hub.TunnelAddress, generation, err
}
