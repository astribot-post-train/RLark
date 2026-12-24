package release

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/observe"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// The release reaches each member cluster as the ServiceAccount rlark-system/rlark-release there (releaseMemberRBAC),
// by a kubeconfig the management plane keeps in the Secret CredentialNamespace/release-<cluster>, labelled with the
// cluster. Station-controller keeps its server at the address the SiteNetwork's names give the cluster's API, so a
// control plane that moves is followed (ReachedAs).
const (
	CredentialNamespace = "rlark-release-member-credentials"
	CredentialKey       = "kubeconfig"
	ClusterLabel        = "rlark.io/cluster-id"
	releaseAccount      = "rlark-release"
	releaseToken        = "rlark-release-token"
	readerAccount       = "rlark-reader"
	// readerHours is how long a token of the reader lasts.
	readerHours = 1
)

// CredentialName is the Secret of a cluster's credential in CredentialNamespace.
func CredentialName(cluster string) string { return "release-" + cluster }

// ReachedMember is a member cluster as its administrator reaches it (Client, Definitions) and as the release's
// credential is to: at Server, verified as ServerName (ReachedAs).
type ReachedMember struct {
	Cluster            string
	Client             kubernetes.Interface
	Definitions        dynamic.Interface
	Server, ServerName string
}

// IssueMemberCredential gives the release its way into a member cluster (credential) and keeps it in the management
// plane, over the one there is: rlarkctl release credential, for a cluster the Gateway did not make.
func IssueMemberCredential(ctx context.Context, management kubernetes.Interface, member ReachedMember, rbac []byte) error {
	secret, err := member.credential(ctx, rbac)
	if err != nil {
		return err
	}
	return createOrUpdate(ctx, management, management.CoreV1().Secrets(CredentialNamespace), secret)
}

// IssueProvisionedCredential does it for a cluster the Gateway makes: the Secret belongs to that provision, and one of
// another writer is not taken over.
func IssueProvisionedCredential(ctx context.Context, management kubernetes.Interface, member ReachedMember, rbac []byte, provision types.UID) error {
	secret, err := member.credential(ctx, rbac)
	if err != nil {
		return err
	}
	if err := createNamespace(ctx, management, CredentialNamespace); err != nil {
		return err
	}
	return ownership.WriteCredential(ctx, management.CoreV1().Secrets(CredentialNamespace), secret, provision)
}

// credential writes what the release may do in the member (rbac, the tree's releaseMemberRBAC) and returns the Secret
// that holds the release's token there, as a kubeconfig.
func (m ReachedMember) credential(ctx context.Context, rbac []byte) (*corev1.Secret, error) {
	definitions, err := declared.Definitions(releaseMemberRBAC, rbac)
	if err != nil {
		return nil, err
	}
	if err := declared.Apply(ctx, m.Definitions, definitions, m.Cluster, nil); err != nil {
		return nil, err
	}
	token, err := waitForReleaseToken(ctx, m.Client)
	if err != nil {
		return nil, fmt.Errorf("cluster %s: the token of %s/%s: %w", m.Cluster, agentNamespace, releaseAccount, err)
	}
	kubeconfig, err := clientcmd.Write(*Kubeconfig(m.Cluster, m.Server, m.ServerName, token.Data["ca.crt"], releaseAccount, string(token.Data["token"])))
	if err != nil {
		return nil, err
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: CredentialNamespace, Name: CredentialName(m.Cluster), Labels: map[string]string{ClusterLabel: m.Cluster}},
		Data:       map[string][]byte{CredentialKey: kubeconfig},
	}, nil
}

// waitForReleaseToken waits until the member has filled in the Secret of the release's token.
func waitForReleaseToken(ctx context.Context, member kubernetes.Interface) (token *corev1.Secret, err error) {
	err = wait.PollUntilContextTimeout(ctx, time.Second, time.Minute, true, func(ctx context.Context) (bool, error) {
		token, err = member.CoreV1().Secrets(agentNamespace).Get(ctx, releaseToken, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		return len(token.Data["token"]) > 0 && len(token.Data["ca.crt"]) > 0, nil
	})
	return token, err
}

// Kubeconfig is a kubeconfig of one cluster at server, verified as serverName by ca, as user by token.
func Kubeconfig(cluster, server, serverName string, ca []byte, user, token string) *clientcmdapi.Config {
	config := clientcmdapi.NewConfig()
	config.Clusters[cluster] = &clientcmdapi.Cluster{Server: server, TLSServerName: serverName, CertificateAuthorityData: ca}
	config.AuthInfos[user] = &clientcmdapi.AuthInfo{Token: token}
	config.Contexts[cluster] = &clientcmdapi.Context{Cluster: cluster, AuthInfo: user}
	config.CurrentContext = cluster
	return config
}

// MemberCredential is the Secret of the release's credential for a cluster, and how it reaches the cluster.
func MemberCredential(ctx context.Context, management kubernetes.Interface, cluster string) (*corev1.Secret, *rest.Config, error) {
	secret, err := management.CoreV1().Secrets(CredentialNamespace).Get(ctx, CredentialName(cluster), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil, fmt.Errorf("cluster %s has no credential of the release (%s/%s): rlarkctl release credential --cluster %s", cluster, CredentialNamespace, CredentialName(cluster), cluster)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("cluster %s: the release's credential: %w", cluster, err)
	}
	config, err := clientcmd.RESTConfigFromKubeConfig(secret.Data[CredentialKey])
	if err != nil {
		return nil, nil, fmt.Errorf("cluster %s: the release's credential: %w", cluster, err)
	}
	return secret, config, nil
}

// ReaderKubeconfig is a kubeconfig of the cluster's reader (astribot/release/member-rbac.yaml): the way of the release's
// credential to the cluster, with a token the release asks the cluster for. No token of the reader is kept anywhere.
func ReaderKubeconfig(ctx context.Context, management kubernetes.Interface, cluster string) ([]byte, error) {
	_, release, err := MemberCredential(ctx, management, cluster)
	if err != nil {
		return nil, err
	}
	member, err := kubernetes.NewForConfig(release)
	if err != nil {
		return nil, err
	}
	seconds := int64(readerHours * 3600)
	token, err := member.CoreV1().ServiceAccounts(agentNamespace).CreateToken(ctx, readerAccount,
		&authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: &seconds}}, metav1.CreateOptions{})
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return nil, fmt.Errorf("cluster %s has no reader yet: a release writes it (astribot/release/member-rbac.yaml): %w", cluster, err)
	}
	if err != nil {
		return nil, fmt.Errorf("cluster %s: a token of the reader: %w", cluster, err)
	}
	return clientcmd.Write(*Kubeconfig(cluster, release.Host, release.ServerName, release.CAData, readerAccount, token.Status.Token))
}

// ReachedAs is how the release's credential reaches a cluster's API, given how its administrator does from here. An API
// whose name the SiteNetwork declares (cp.<…>.rlark.internal) is reached at the address given there and verified as the
// name; any other as the administrator reaches it.
func ReachedAs(ctx context.Context, management dynamic.Interface, administrator *rest.Config) (server, serverName string, err error) {
	api, err := url.Parse(administrator.Host)
	if err != nil {
		return "", "", err
	}
	name := cmp.Or(administrator.ServerName, api.Hostname())
	network, err := observe.ReadSiteNetwork(ctx, management)
	if err != nil {
		return "", "", fmt.Errorf("SiteNetwork station-system/default: %w", err)
	}
	for _, entry := range network.Spec.Names {
		if entry.Name == name {
			return "https://" + net.JoinHostPort(entry.Address, cmp.Or(api.Port(), "443")), name, nil
		}
	}
	return administrator.Host, administrator.ServerName, nil
}

// MemberConfigs are the clusters of the management plane, each as its credential reaches it, and the delisted ones it
// leaves out. Only an administrator's delisting (machines given back, declaration kept) leaves a cluster out: one that
// is merely Offline, its heartbeat lost, may be one a release broke and is reached like any other.
func MemberConfigs(ctx context.Context, management dynamic.Interface, core kubernetes.Interface) (map[string]*rest.Config, []string, error) {
	clusters, err := observe.Clusters(ctx, management)
	if err != nil {
		return nil, nil, err
	}
	configs := map[string]*rest.Config{}
	var delisted []string
	for _, name := range slices.Sorted(maps.Keys(clusters)) {
		if clusters[name].Spec.Delisted {
			delisted = append(delisted, name)
			continue
		}
		if _, configs[name], err = MemberCredential(ctx, core, name); err != nil {
			return nil, nil, err
		}
	}
	return configs, delisted, nil
}
