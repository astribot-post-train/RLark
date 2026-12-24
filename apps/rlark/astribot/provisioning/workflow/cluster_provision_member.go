package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationmember"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm"
	rlarkadmtypes "github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
)

// The release's record in kcp (rlarkctl release apply writes it after every release it brings the site to): the
// images and the Addon versions a new cluster is made with, and the files of the release's tree it applies to a
// member cluster. A new cluster is made at the release the site is at, never as some other cluster is.
const (
	releaseFileMemberRBAC        = "member-rbac.yaml"
	releaseFileOperationRBAC     = "node-operation-member-rbac.yaml"
	releaseFileStationAgent      = "station-agent.yaml"
	releaseFileReleaseMemberRBAC = "release-member-rbac.yaml"

	stationMemberCredentialNamespace    = "station-member-credentials"
	stationOperationCredentialNamespace = "station-operation-member-credentials"
	stationMemberNamespace              = "station-system"
)

type releaseAddon struct {
	Version string            `json:"version"`
	Values  map[string]string `json:"values,omitempty"`
}

type provisionRelease struct {
	Name     string
	Registry string
	Images   map[string]string
	Addons   map[string]releaseAddon
	Files    map[string]string
}

// currentRelease reads the record, and refuses one that lacks what a new cluster is made with.
func (g *Service) currentRelease(ctx context.Context) (provisionRelease, error) {
	record, err := g.rawClient.CoreV1().ConfigMaps(release.RecordNamespace).Get(ctx, release.RecordName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return provisionRelease{}, fmt.Errorf("there is no release record (%s/%s): "+
			"a cluster is made at the release the site is at, which the release command records",
			release.RecordNamespace, release.RecordName)
	}
	if err != nil {
		return provisionRelease{}, fmt.Errorf("read the release record: %w", err)
	}
	release := provisionRelease{Name: record.Data["release"], Registry: record.Data["registry"], Files: map[string]string{}}
	if err := json.Unmarshal([]byte(record.Data["images.json"]), &release.Images); err != nil {
		return provisionRelease{}, fmt.Errorf("the release record's images.json: %w", err)
	}
	if err := json.Unmarshal([]byte(record.Data["addons.json"]), &release.Addons); err != nil {
		return provisionRelease{}, fmt.Errorf("the release record's addons.json: %w", err)
	}
	var missing []string
	for _, image := range []string{"cluster-agent", "tools", "node-agent", "station-agent", "station-wireguard"} {
		if release.Images[image] == "" {
			missing = append(missing, "image "+image)
		}
	}
	for _, file := range []string{releaseFileMemberRBAC, releaseFileOperationRBAC, releaseFileStationAgent, releaseFileReleaseMemberRBAC} {
		if release.Files[file] = record.Data[file]; release.Files[file] == "" {
			missing = append(missing, file)
		}
	}
	if release.Registry == "" {
		missing = append(missing, "registry")
	}
	if len(missing) > 0 {
		return provisionRelease{}, fmt.Errorf("the release record %s has no %s", release.Name, strings.Join(missing, ", "))
	}
	return release, nil
}

// registryOf is the registry a docker config's single entry is for.
func registryOf(dockerConfigJSON string) string {
	var config struct {
		Auths map[string]json.RawMessage `json:"auths"`
	}
	_ = json.Unmarshal([]byte(dockerConfigJSON), &config)
	for registry := range config.Auths {
		return registry
	}
	return ""
}

func (r *provisionRun) agent(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	clusterUID, err := r.g.reserveProvisionCluster(ctx, p)
	if err != nil {
		return "", err
	}
	admin, err := r.needAdmin(ctx, p)
	if err != nil {
		return "", err
	}
	rel, err := r.g.currentRelease(ctx)
	if err != nil {
		return "", err
	}
	member, err := stationmember.New(admin)
	if err != nil {
		return "", err
	}
	if readback, err := r.g.connectAgent(ctx, admin, rel, p); err != nil {
		return readback, err
	}
	readback, err := r.g.bringNodeAgentsOnline(ctx, member, rel, p, clusterUID)
	if err != nil {
		return readback, err
	}
	// Online took minutes, in which the Cluster can be deleted and its credentials cleared: one issued after that would
	// stay for a cluster no one has.
	if err := r.g.checkProvisionCluster(ctx, p, clusterUID); err != nil {
		return readback, err
	}
	stored, err := r.g.issueReleaseCredential(ctx, member, rel, p)
	return readback + stored, err
}

// connectAgent installs the cluster's agent and waits until it reports in.
func (g *Service) connectAgent(
	ctx context.Context, admin *rest.Config, rel provisionRelease, p *rlarkv1alpha1.ClusterProvision,
) (string, error) {
	if err := g.installAgent(ctx, admin, rel, p); err != nil {
		return "", err
	}
	connected := func(status rlarkv1alpha1.ClusterStatus) bool {
		return meta.IsStatusConditionTrue(status.Conditions, rlarkv1alpha1.ConditionTypeAgentConnected)
	}
	return "the agent is installed", g.waitCluster(ctx, p.Name, 5*time.Minute, "its agent connected", connected)
}

// bringNodeAgentsOnline declares the node agents of a cluster whose agent reports in: its nodes, and so the Cluster, are
// online once they run.
func (g *Service) bringNodeAgentsOnline(
	ctx context.Context, member *stationmember.Member, rel provisionRelease, p *rlarkv1alpha1.ClusterProvision, clusterUID types.UID,
) (string, error) {
	const reported = "the agent reports in"
	if err := g.declareNodeAgents(ctx, p, clusterUID, rel.Images["node-agent"]); err != nil {
		return reported, fmt.Errorf("declare the node agents and the cluster's type: %w", err)
	}
	nodeAgents, err := member.DaemonSetReady(ctx, "rlark-system", "rlark-agent-node", 5*time.Minute)
	if err != nil {
		return reported, err
	}
	online := func(status rlarkv1alpha1.ClusterStatus) bool { return status.Phase == rlarkv1alpha1.ClusterOnline }
	if err := g.waitCluster(ctx, p.Name, 5*time.Minute, "Online", online); err != nil {
		return reported + "; node agents " + nodeAgents, err
	}
	image := rel.Images["cluster-agent"]
	digest := strings.TrimPrefix(image[strings.LastIndex(image, "@")+1:], "sha256:")
	return fmt.Sprintf("Cluster %s Online (agent %s…); node agents %s", p.Name, provisioning.ShortDigest(digest), nodeAgents), nil
}

// issueReleaseCredential gives the release an account of its own in the cluster, which the release's tree states, at the
// address the site's names give the control plane's name (release.ReachedAs).
func (g *Service) issueReleaseCredential(
	ctx context.Context, member *stationmember.Member, rel provisionRelease, p *rlarkv1alpha1.ClusterProvision,
) (string, error) {
	if err := release.IssueMemberCredential(
		ctx, member.Client, member.Dynamic, g.rawClient, p.Name, member.Config.Host, p.Status.Facts.ControlPlaneName,
		[]byte(rel.Files[releaseFileReleaseMemberRBAC]), p.UID,
	); err != nil {
		return "", fmt.Errorf("the release's credential: %w", err)
	}
	return "; the release's credential stored (" + release.CredentialNamespace + "/" + release.CredentialName(p.Name) + ")", nil
}

// registryPullSecrets returns all pull secrets delivered to agentID and the name of the one for relRegistry.
func (g *Service) registryPullSecrets(
	ctx context.Context, agentID, relRegistry string,
) ([]registry.ImagePullSecret, string, error) {
	pulls, err := g.hooks.ImagePullSecretsOf(ctx, agentID)
	if err != nil {
		return nil, "", fmt.Errorf("read the cluster's image registry credentials: %w", err)
	}
	for _, s := range pulls {
		if registryOf(s.DockerConfigJSON) == relRegistry {
			return pulls, s.Name, nil
		}
	}
	return nil, "", fmt.Errorf("no image registry credential for %s is given to %s: include it in the credential's cluster selection", relRegistry, agentID)
}

// installAgent installs the cluster's agent with a certificate of its own and the release's images, pulled with the
// registry credentials RLark gives the cluster.
func (g *Service) installAgent(
	ctx context.Context, admin *rest.Config, rel provisionRelease, p *rlarkv1alpha1.ClusterProvision,
) error {
	agentID := provisionAgentID(p.Name)
	_, _, caPEM, err := g.hooks.GetKCPAdminCerts()
	if err != nil {
		return fmt.Errorf("read the management plane's CA: %w", err)
	}
	certPEM, keyPEM, err := g.hooks.SignCertViaServer(agentID)
	if err != nil {
		return fmt.Errorf("sign the agent's certificate: %w", err)
	}
	if err := g.hooks.StoreProvisionAgentCertSecret(ctx, agentID, caPEM, []byte(certPEM), []byte(keyPEM), p.UID); err != nil {
		return err
	}
	pulls, _, err := g.registryPullSecrets(ctx, agentID, rel.Registry)
	if err != nil {
		return err
	}
	credentials := make([]rlarkadmtypes.ImagePullCredential, 0, len(pulls))
	for _, pull := range pulls {
		credentials = append(credentials, rlarkadmtypes.ImagePullCredential{Name: pull.Name, DockerConfigJSON: pull.DockerConfigJSON})
	}
	err = rlarkadm.InstallTo(ctx, admin, &rlarkadmtypes.DeployConfig{
		Plane:               rlarkadmtypes.PlaneData,
		ControlPlaneAddress: g.serverAddress,
		Cert:                &rlarkadmtypes.CertConfig{CACert: string(caPEM), AgentCert: certPEM, AgentKey: keyPEM},
		Kubernetes: &rlarkadmtypes.KubernetesEnv{
			AgentImage: rel.Images["cluster-agent"], Image: rel.Images["tools"],
			ImagePullPolicy:       "IfNotPresent",
			AstribotKubernetesEnv: rlarkadmtypes.AstribotKubernetesEnv{ImagePullCredentials: credentials},
		},
	})
	if err != nil {
		return fmt.Errorf("install the cluster agent: %w", err)
	}
	return nil
}

// declareNodeAgents turns on the provisioned Cluster's node agents and labels its type, if it is still the Cluster
// this making reserved.
func (g *Service) declareNodeAgents(
	ctx context.Context, p *rlarkv1alpha1.ClusterProvision, clusterUID types.UID, image string,
) error {
	clusters := g.kubeClient.RlinfV1alpha1().Clusters()
	return changeObject(ctx, p.Name, clusters.Get, clusters.Update, func(cluster *rlarkv1alpha1.Cluster) error {
		if cluster.UID != clusterUID || cluster.DeletionTimestamp != nil {
			return fmt.Errorf("the provisioned Cluster was replaced")
		}
		cluster.Spec.NodeAgents = &rlarkv1alpha1.ClusterNodeAgents{Enabled: true, Image: image}
		metav1.SetMetaDataLabel(&cluster.ObjectMeta, provisioning.ClusterTypeLabel, p.Labels[provisioning.ClusterTypeLabel])
		return nil
	})
}

// waitCluster waits until the Cluster's status is what reached tells, which what names.
func (g *Service) waitCluster(
	ctx context.Context, name string, within time.Duration, what string, reached func(rlarkv1alpha1.ClusterStatus) bool,
) error {
	phase := "absent"
	late := func() string { return fmt.Sprintf("cluster %s is %s after %s, not %s", name, phase, within, what) }
	return await(within, late, func() (bool, error) {
		cluster, err := g.kubeClient.RlinfV1alpha1().Clusters().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		phase = string(cluster.Status.Phase)
		return reached(cluster.Status), nil
	})
}

// station registers the cluster with the site's Station: what the cluster runs for it, and how the management
// plane reaches its API. The tunnel of a node the installer made is a host service (station.rlark.io/network=host,
// which the installer gives the node), so the node runs station-agent-host.
func (r *provisionRun) station(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	admin, err := r.needAdmin(ctx, p)
	if err != nil {
		return "", err
	}
	release, err := r.g.currentRelease(ctx)
	if err != nil {
		return "", err
	}
	ca, err := os.ReadFile(r.g.stationCAFile)
	if err != nil {
		return "", fmt.Errorf("read Station API's CA: %w", err)
	}
	// The image registry credential RLark delivers into station-system, for the release's registry.
	_, pull, err := r.g.registryPullSecrets(ctx, provisionAgentID(p.Name), release.Registry)
	if err != nil {
		return "", err
	}
	m, err := stationmember.New(admin)
	if err != nil {
		return "", err
	}
	facts := p.Status.Facts
	if err := stationmember.Register(ctx, m, r.g.rawClient, stationmember.Registration{
		Cluster: p.Name, APIName: facts.ControlPlaneName, ProvisionUID: p.UID,
		StationAPIURL: "https://" + r.g.stationBootstrap.TunnelAddress(), StationAPICA: ca,
		AgentImage: release.Images["station-agent"], WireguardImage: release.Images["station-wireguard"], PullSecret: pull,
		Manifests: stationmember.Manifests{
			MemberRBAC: release.Files[releaseFileMemberRBAC], OperationRBAC: release.Files[releaseFileOperationRBAC],
			StationAgent: release.Files[releaseFileStationAgent],
		},
	}); err != nil {
		return "", err
	}
	host, err := m.DaemonSetReady(ctx, stationmember.Namespace, "station-agent-host", 5*time.Minute)
	if err != nil {
		return "member credentials stored", err
	}
	readback := "member credentials stored; " + host
	enrolled, err := r.g.awaitControlPlaneEnrolled(ctx, p.Name, facts.NodeName)
	return readback + enrolled, err
}

// awaitControlPlaneEnrolled waits until the control plane's node has enrolled with the network, and then forgets its
// bootstrap credential (forgetControlPlane).
func (g *Service) awaitControlPlaneEnrolled(ctx context.Context, cluster, node string) (string, error) {
	var phase stationv1alpha1.NetworkEnrollmentPhase
	if err := await(5*time.Minute, func() string {
		return fmt.Sprintf("the network enrollment of %s is %q after 5 min (station-agent-host's log says why)", node, phase)
	}, func() (bool, error) {
		enrollment, err := g.networkEnrollment(ctx, cluster, node)
		if err != nil {
			return false, err
		}
		if enrollment != nil {
			phase = enrollment.Status.Phase
		}
		network, err := g.siteNetwork(ctx)
		if err != nil {
			return false, err
		}
		return phase == stationv1alpha1.NetworkEnrollmentEnrolled && provisioning.Declared(network, cluster, node) == "", nil
	}); err != nil {
		return "", err
	}
	return "; " + node + " Enrolled", g.forgetControlPlane(ctx, cluster)
}
