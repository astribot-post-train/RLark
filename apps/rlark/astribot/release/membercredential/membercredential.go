// Package membercredential is the release's way into the member clusters: as the ServiceAccount
// rlark-system/rlark-release there (RBACFile), by a kubeconfig the management plane keeps in the Secret
// Namespace/release-<cluster>, labelled with the cluster. Station-controller keeps its server at the address the
// SiteNetwork's names give the cluster's API, so a control plane that moves is followed (ReachedAs).
package membercredential

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/kubewrite"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/observe"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	// Namespace is the management plane's namespace of the credentials.
	Namespace = "rlark-release-member-credentials"
	// RBACFile is the release's tree's file that states what the release may do in a member cluster.
	RBACFile = "astribot/release/member-rbac.yaml"

	kubeconfigKey  = "kubeconfig"
	clusterLabel   = "rlark.io/cluster-id"
	agentNamespace = clusterupgrade.Namespace
	releaseAccount = "rlark-release"
	releaseToken   = "rlark-release-token"
	readerAccount  = "rlark-reader"
	// readerHours is how long a token of the reader lasts.
	readerHours = 1
)

// SecretName is the Secret of a cluster's credential in Namespace.
func SecretName(cluster string) string { return "release-" + cluster }

// Member is a member cluster as its administrator reaches it (Client, Definitions) and as the release's
// credential is to: at Server, verified as ServerName (ReachedAs).
type Member struct {
	Cluster            string
	Client             kubernetes.Interface
	Definitions        dynamic.Interface
	Server, ServerName string
}

// Issue makes the release's credential for a member cluster the Gateway did not make (rlarkctl release credential) and
// stores it, over the one there is.
func Issue(ctx context.Context, management kubernetes.Interface, member Member, rbac []byte) error {
	secret, err := member.credential(ctx, rbac)
	if err != nil {
		return err
	}
	if err := kubewrite.CreateNamespace(ctx, management, Namespace); err != nil {
		return err
	}
	return kubewrite.Upsert(ctx, management.CoreV1().Secrets(Namespace), secret, func(current *corev1.Secret) {
		// An annotation of the provision that wrote it before goes: the credential is no longer that one's.
		current.Labels, current.Annotations, current.Data = secret.Labels, nil, secret.Data
	})
}

// IssueProvisioned makes it for a cluster the Gateway makes: the Secret belongs to that provision, and one of another
// writer is not taken over.
func IssueProvisioned(ctx context.Context, management kubernetes.Interface, member Member, rbac []byte, provision types.UID) error {
	secret, err := member.credential(ctx, rbac)
	if err != nil {
		return err
	}
	if err := kubewrite.CreateNamespace(ctx, management, Namespace); err != nil {
		return err
	}
	return ownership.WriteCredential(ctx, management.CoreV1().Secrets(Namespace), secret, provision)
}

// credential writes what the release may do in the member (rbac, the tree's RBACFile) and returns the Secret
// that holds the release's token there, as a kubeconfig.
func (m Member) credential(ctx context.Context, rbac []byte) (*corev1.Secret, error) {
	definitions, err := declared.Definitions(RBACFile, rbac)
	if err != nil {
		return nil, err
	}
	if err := declared.Apply(ctx, m.Definitions, definitions, m.Cluster, nil); err != nil {
		return nil, err
	}
	token, err := identity.WaitToken(ctx, m.Client, agentNamespace, releaseToken)
	if err != nil {
		return nil, fmt.Errorf("cluster %s: %w", m.Cluster, err)
	}
	kubeconfig, err := clientcmd.Write(*identity.TokenKubeconfig(m.Cluster, m.Server, m.ServerName, token.Data[corev1.ServiceAccountRootCAKey], releaseAccount, string(token.Data[corev1.ServiceAccountTokenKey])))
	if err != nil {
		return nil, err
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: SecretName(m.Cluster), Labels: map[string]string{clusterLabel: m.Cluster}},
		Data:       map[string][]byte{kubeconfigKey: kubeconfig},
	}, nil
}

// Config is how the release's credential for a cluster reaches it.
func Config(ctx context.Context, management kubernetes.Interface, cluster string) (*rest.Config, error) {
	secret, err := management.CoreV1().Secrets(Namespace).Get(ctx, SecretName(cluster), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("cluster %s has no credential of the release (%s/%s): rlarkctl release credential --cluster %s", cluster, Namespace, SecretName(cluster), cluster)
	}
	if err != nil {
		return nil, fmt.Errorf("cluster %s: the release's credential: %w", cluster, err)
	}
	config, err := clientcmd.RESTConfigFromKubeConfig(secret.Data[kubeconfigKey])
	if err != nil {
		return nil, fmt.Errorf("cluster %s: the release's credential: %w", cluster, err)
	}
	return config, nil
}

// ReaderKubeconfig is a kubeconfig of the cluster's reader (astribot/release/member-rbac.yaml): the way of the release's
// credential to the cluster, with a token the release asks the cluster for. No token of the reader is kept anywhere.
func ReaderKubeconfig(ctx context.Context, management kubernetes.Interface, cluster string) ([]byte, error) {
	release, err := Config(ctx, management, cluster)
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
	return clientcmd.Write(*identity.TokenKubeconfig(cluster, release.Host, release.ServerName, release.CAData, readerAccount, token.Status.Token))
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
	network, err := stationresource.ReadSiteNetwork(ctx, management)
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

// Configs are the clusters of the management plane, each as its credential reaches it, and the delisted ones it
// leaves out. Only an administrator's delisting (machines given back, declaration kept) leaves a cluster out: one that
// is merely Offline, its heartbeat lost, may be one a release broke and is reached like any other.
func Configs(ctx context.Context, management dynamic.Interface, core kubernetes.Interface) (map[string]*rest.Config, []string, error) {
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
		if configs[name], err = Config(ctx, core, name); err != nil {
			return nil, nil, err
		}
	}
	return configs, delisted, nil
}
