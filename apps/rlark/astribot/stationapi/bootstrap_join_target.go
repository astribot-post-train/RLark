package stationapi

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// clusterRefusal is a redemption the machine's cluster refuses, said as an administrator acts on it. The machine redeems
// its code again once that is fixed.
type clusterRefusal struct{ Reason string }

func (r *clusterRefusal) Error() string { return r.Reason }

// memberRefusal says what the cluster refused Station API, and which part of astribot/station/deploy/member-rbac.yaml
// lets it when it is permission.
func memberRefusal(clusterID, what, role string, err error) *clusterRefusal {
	if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		return &clusterRefusal{fmt.Sprintf(msgMemberForbidden, what, clusterID, role)}
	}
	return &clusterRefusal{fmt.Sprintf(msgMemberFailed, what, clusterID, err)}
}

// joinTarget is a cluster that can give a machine what it joins with. A machine joins where every node of the
// cluster reaches its API: what cluster-info says, which kubeadm join goes on with after its discovery anyway.
type joinTarget struct {
	id     string
	member kubernetes.Interface
	// server is the host:port of its API, caHash the hash of the CA the machine pins.
	server, caHash string
}

// joinable reads what the machine's cluster gives it to join with (kube-public/cluster-info) and checks that
// Station API may make a join token there.
func (b *Bootstrap) joinable(ctx context.Context, clusterID string) (*joinTarget, error) {
	member, err := b.Member(ctx, clusterID)
	if err != nil {
		return nil, &clusterRefusal{fmt.Sprintf(msgMemberUnreached, clusterID, err)}
	}
	info, err := member.CoreV1().ConfigMaps("kube-public").Get(ctx, "cluster-info", metav1.GetOptions{})
	if err != nil {
		return nil, memberRefusal(clusterID, msgReadClusterInfo, "station-api-cluster-info", err)
	}
	server, caHash, err := clusterEndpoint(clusterID, info.Data["kubeconfig"])
	if err != nil {
		return nil, err
	}
	review, err := member.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authorizationv1.ResourceAttributes{Namespace: "kube-system", Verb: "create", Resource: "secrets"},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return nil, memberRefusal(clusterID, msgCheckJoinToken, "station-api-join-token", err)
	}
	if !review.Status.Allowed {
		return nil, &clusterRefusal{fmt.Sprintf(msgMemberForbidden, msgCreateJoinToken, clusterID, "station-api-join-token")}
	}
	return &joinTarget{clusterID, member, server, caHash}, nil
}

// clusterEndpoint is where the kubeconfig of a cluster-info says the cluster's API is, and the hash of its CA.
func clusterEndpoint(clusterID, text string) (server, caHash string, err error) {
	kubeconfig, err := clientcmd.Load([]byte(text))
	if err != nil || len(kubeconfig.Clusters) != 1 {
		return "", "", &clusterRefusal{fmt.Sprintf(msgNoSingleCluster, clusterID)}
	}
	cluster := slices.Collect(maps.Values(kubeconfig.Clusters))[0]
	endpoint, err := url.Parse(cluster.Server)
	if err != nil || endpoint.Host == "" {
		return "", "", &clusterRefusal{fmt.Sprintf(msgNoAPIAddress, clusterID)}
	}
	block, _ := pem.Decode(cluster.CertificateAuthorityData)
	if block == nil {
		return "", "", &clusterRefusal{fmt.Sprintf(msgNoCACertificate, clusterID)}
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", "", &clusterRefusal{fmt.Sprintf(msgBadCACertificate, clusterID, err)}
	}
	return endpoint.Host, "sha256:" + stationidentity.HexDigest(certificate.RawSubjectPublicKeyInfo), nil
}

// newJoinToken creates a kubeadm bootstrap token that lives half an hour, with the hash of the cluster's CA kubeadm join
// pins.
func (c *joinTarget) newJoinToken(ctx context.Context, nodeName string, now time.Time) (nodeapi.ClusterJoin, error) {
	id, secret := nodeadmission.RandomText(6), nodeadmission.RandomText(16)
	_, err := c.member.CoreV1().Secrets("kube-system").Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "bootstrap-token-" + id, Namespace: "kube-system"},
		Type:       corev1.SecretTypeBootstrapToken,
		StringData: map[string]string{
			"token-id": id, "token-secret": secret, "expiration": now.Add(30 * time.Minute).UTC().Format(time.RFC3339),
			"usage-bootstrap-authentication": "true", "usage-bootstrap-signing": "true",
			"auth-extra-groups": "system:bootstrappers:kubeadm:default-node-token",
			"description":       "RLark node admission of " + nodeName,
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return nodeapi.ClusterJoin{}, memberRefusal(c.id, msgCreateJoinToken, "station-api-join-token", err)
	}
	return nodeapi.ClusterJoin{APIServer: c.server, Token: id + "." + secret, CACertHash: c.caHash}, nil
}
