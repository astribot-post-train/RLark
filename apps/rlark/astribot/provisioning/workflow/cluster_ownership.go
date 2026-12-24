package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/membercredential"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationmember"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const provisionClusterReceipt = "rlark.io/provisioned-cluster-uid"

// clusterBoundToProvision is whether the Cluster is the one, of uid, that the making reserved.
func clusterBoundToProvision(cluster *rlarkv1alpha1.Cluster, p *rlarkv1alpha1.ClusterProvision, uid types.UID) bool {
	return cluster.UID == uid && cluster.Annotations[ownership.ProvisionUID] == string(p.UID)
}

// clusterHeldByProvision is whether the making can go on with the Cluster: the one it reserved, live and with its own
// agent namespace.
func clusterHeldByProvision(cluster *rlarkv1alpha1.Cluster, p *rlarkv1alpha1.ClusterProvision, uid types.UID) bool {
	return clusterBoundToProvision(cluster, p, uid) && cluster.DeletionTimestamp == nil && cluster.Spec.AgentNamespace == p.Name
}

// Reserve the name before agent registration can create a Cluster independently.
// A later attempt to reserve the same name needs the same provisioning receipt.
func (g *Service) reserveProvisionCluster(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (types.UID, error) {
	client := g.kubeClient.RlinfV1alpha1().Clusters()
	cluster, err := client.Get(ctx, p.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) && p.Annotations[provisionClusterReceipt] == "" {
		cluster, err = client.Create(ctx, &rlarkv1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: p.Name, Annotations: map[string]string{ownership.ProvisionUID: string(p.UID)}},
			Spec:       rlarkv1alpha1.ClusterSpec{AgentNamespace: p.Name},
		}, metav1.CreateOptions{})
	}
	if err != nil {
		return "", err
	}
	if !clusterHeldByProvision(cluster, p, cluster.UID) {
		return "", fmt.Errorf("cluster %s does not belong to this provision", p.Name)
	}
	provisions := g.kubeClient.RlinfV1alpha1().ClusterProvisions()
	err = changeObject(ctx, p.Name, provisions.Get, provisions.Update, func(current *rlarkv1alpha1.ClusterProvision) error {
		if current.UID != p.UID || current.DeletionTimestamp != nil {
			return fmt.Errorf("cluster provision %s was replaced", p.Name)
		}
		if uid := current.Annotations[provisionClusterReceipt]; uid != "" {
			if uid == string(cluster.UID) {
				return errUnchanged
			}
			return fmt.Errorf("cluster %s was replaced", p.Name)
		}
		metav1.SetMetaDataAnnotation(&current.ObjectMeta, provisionClusterReceipt, string(cluster.UID))
		return nil
	})
	return cluster.UID, err
}

// checkProvisionCluster refuses to go on with a Cluster that is not the one the making reserved.
func (g *Service) checkProvisionCluster(ctx context.Context, p *rlarkv1alpha1.ClusterProvision, uid types.UID) error {
	cluster, err := g.kubeClient.RlinfV1alpha1().Clusters().Get(ctx, p.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if !clusterHeldByProvision(cluster, p, uid) {
		return fmt.Errorf("the live Cluster UID is not bound to this provision")
	}
	return nil
}

// provisionCredentials are the Secrets the making of cluster writes in the management plane.
func (g *Service) provisionCredentials(cluster string) []types.NamespacedName {
	return []types.NamespacedName{
		{Namespace: g.namespace, Name: "rlark-agent-cert-" + provisionAgentID(cluster)},
		{Namespace: membercredential.Namespace, Name: membercredential.SecretName(cluster)},
		{Namespace: stationmember.OperationCredentialNamespace, Name: memberclient.SecretName(cluster)},
		{Namespace: stationmember.CredentialNamespace, Name: memberclient.SecretName(cluster)},
	}
}

// provisionNetworkReceipt is the receipt the SiteNetwork holds for the declarations of the provision's cluster, and the
// one it holds when they are this provision's.
func provisionNetworkReceipt(p *rlarkv1alpha1.ClusterProvision, network *stationv1alpha1.SiteNetwork) (owner, receipt string) {
	facts := p.Status.Facts
	receipt = siteProvisionReceipt(p.UID, network.UID, controlPlaneName(p.Name),
		facts.NodeName, facts.TunnelAddress, facts.PublicKey, p.Spec.Site)
	return network.Annotations[siteProvisionAnnotation(p.Name)], receipt
}

// A declaration can be partially removed. Remaining entries must still agree
// with the provision, and sibling node and site records stay independent.
func provisionNetworkDeclared(p *rlarkv1alpha1.ClusterProvision, network *stationv1alpha1.SiteNetwork) (present, matches bool) {
	facts := p.Status.Facts
	matches = true
	if address := provisioning.NameAddress(network.Spec.Names, controlPlaneName(p.Name)); address != "" {
		present, matches = true, address == facts.TunnelAddress
	}
	if node, declared := provisioning.DeclaredNode(network, p.Name, facts.NodeName); declared {
		// A making by a code has no key and declares no node: one declared for it is an administrator's.
		own := facts.PublicKey != "" && node.PublicKey == facts.PublicKey && node.Address == facts.TunnelAddress
		present, matches = true, matches && own
	}
	for _, site := range network.Spec.Sites {
		if slices.Contains(site.Clusters, p.Name) {
			present, matches = true, matches && site.Name == p.Spec.Site
		}
	}
	return present, matches
}

// controlPlaneName is the global name of a cluster's control plane in the SiteNetwork.
func controlPlaneName(cluster string) string { return "cp." + cluster + ".rlark.internal" }

func siteProvisionAnnotation(cluster string) string {
	// A DNS label can be 63 characters, so hash it into the annotation name.
	hash := sha256.Sum256([]byte(cluster))
	return fmt.Sprintf("rlark.io/site-provision-%x", hash[:16])
}

func siteProvisionReceipt(provision, network types.UID, name, node, address, key, site string) string {
	payload, _ := json.Marshal([]string{string(provision), string(network), name, node, address, key, site})
	return fmt.Sprintf("%x", sha256.Sum256(payload))
}
