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

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// The release reaches each member cluster as the ServiceAccount rlark-system/rlark-release there (releaseMemberRBAC
// states what it may do), by a kubeconfig the management plane keeps for the cluster: the Secret
// CredentialNamespace/release-<cluster>, key kubeconfig, labelled with the cluster. Its server is the address the
// SiteNetwork's names give the cluster's API and its tls-server-name that name, as Station's member credentials:
// station-controller keeps the address at what the names say, so a control plane that moves is followed (ReachedAs).
const (
	CredentialNamespace = "rlark-release-member-credentials"
	credentialKey       = "kubeconfig"
	ClusterLabel        = "rlark.io/cluster-id"
	releaseAccount      = "rlark-release"
	releaseToken        = "rlark-release-token"
	readerAccount       = "rlark-reader"
	// readerHours is how long a token of the reader lasts.
	readerHours = 1
)

// CredentialName is the Secret of a cluster's credential in CredentialNamespace.
func CredentialName(cluster string) string { return "release-" + cluster }

// IssueMemberCredential gives the release its way into a member cluster: what it may do there (rbac, the tree's
// astribot/release/member-rbac.yaml, which holds its ServiceAccount and the Secret of its token) written by member,
// whoever administers the cluster; then the token as a kubeconfig whose server is server, verified as serverName
// (ReachedAs: the address the site's names give the API's name, and that name), kept in the management plane. The
// Gateway does it for a cluster it makes; rlarkctl release credential for one it did not.
func IssueMemberCredential(ctx context.Context, member kubernetes.Interface, memberDefinitions dynamic.Interface, management kubernetes.Interface, cluster, server, serverName string, rbac []byte, provisionUID types.UID) error {
	definitions, err := ParseDefinitions(releaseMemberRBAC, rbac)
	if err != nil {
		return err
	}
	if err := applyDefinitions(ctx, memberDefinitions, definitions, cluster, nil); err != nil {
		return err
	}
	var token *corev1.Secret
	if err := wait.PollUntilContextTimeout(ctx, time.Second, time.Minute, true, func(ctx context.Context) (bool, error) {
		token, err = member.CoreV1().Secrets(agentNamespace).Get(ctx, releaseToken, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		return len(token.Data["token"]) > 0 && len(token.Data["ca.crt"]) > 0, nil
	}); err != nil {
		return fmt.Errorf("cluster %s: the token of %s/%s: %w", cluster, agentNamespace, releaseAccount, err)
	}
	kubeconfig, err := clientcmd.Write(*kubeconfigFor(cluster, server, serverName, token.Data["ca.crt"], releaseAccount, string(token.Data["token"])))
	if err != nil {
		return err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: CredentialNamespace, Name: CredentialName(cluster), Labels: map[string]string{ClusterLabel: cluster}},
		Data:       map[string][]byte{credentialKey: kubeconfig},
	}
	secrets := management.CoreV1().Secrets(CredentialNamespace)
	if provisionUID == "" {
		return createOrUpdate(ctx, management, secrets, secret)
	}
	if err := createNamespace(ctx, management, CredentialNamespace); err != nil {
		return err
	}
	return ownership.WriteCredential(ctx, secrets, secret, provisionUID)
}

// kubeconfigFor is a kubeconfig of one cluster at server, verified as serverName by ca, as user by token.
func kubeconfigFor(cluster, server, serverName string, ca []byte, user, token string) *clientcmdapi.Config {
	config := clientcmdapi.NewConfig()
	config.Clusters[cluster] = &clientcmdapi.Cluster{Server: server, TLSServerName: serverName, CertificateAuthorityData: ca}
	config.AuthInfos[user] = &clientcmdapi.AuthInfo{Token: token}
	config.Contexts[cluster] = &clientcmdapi.Context{Cluster: cluster, AuthInfo: user}
	config.CurrentContext = cluster
	return config
}

// ReaderKubeconfig is a kubeconfig of the cluster's reader (astribot/release/member-rbac.yaml, which every release
// writes): the release's credential's way to the cluster, with a token of the reader for an hour, which the release
// asks the cluster for (TokenRequest); no token of the reader is kept anywhere.
func ReaderKubeconfig(ctx context.Context, management kubernetes.Interface, cluster string) ([]byte, error) {
	secret, err := management.CoreV1().Secrets(CredentialNamespace).Get(ctx, CredentialName(cluster), metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("cluster %s: the release's credential: %w", cluster, err)
	}
	config, err := clientcmd.Load(secret.Data[credentialKey])
	if err != nil {
		return nil, fmt.Errorf("cluster %s: %w", cluster, err)
	}
	rest, err := clientcmd.NewDefaultClientConfig(*config, nil).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("cluster %s: %w", cluster, err)
	}
	member, err := kubernetes.NewForConfig(rest)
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
	config.AuthInfos = map[string]*clientcmdapi.AuthInfo{readerAccount: {Token: token.Status.Token}}
	for _, context := range config.Contexts {
		context.AuthInfo = readerAccount
	}
	return clientcmd.Write(*config)
}

// ReachedAs is how the release's credential reaches a cluster's API, given how its administrator does from here
// (administrator.Host, verified as its tls-server-name or the host's name): where the SiteNetwork's names declare that
// name (cp.<…>.rlark.internal), at the address they give it, verified as the name, which station-controller keeps
// current; as the administrator does otherwise (a cluster whose API the site does not name).
func ReachedAs(ctx context.Context, management dynamic.Interface, administrator *rest.Config) (server, serverName string, err error) {
	api, err := url.Parse(administrator.Host)
	if err != nil {
		return "", "", err
	}
	name := cmp.Or(administrator.ServerName, api.Hostname())
	object, err := management.Resource(stationidentity.SiteNetworkGVR).Namespace(identity.StationNamespace).Get(ctx, "default", metav1.GetOptions{})
	var network siteNetworkObject
	if err == nil {
		err = runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &network)
	}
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
	clusters, err := list[rlark.Cluster](ctx, management.Resource(stationidentity.RLarkClusterGVR))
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
		secret, err := core.CoreV1().Secrets(CredentialNamespace).Get(ctx, CredentialName(name), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil, nil, fmt.Errorf("cluster %s has no credential of the release (%s/%s): rlarkctl release credential --cluster %s", name, CredentialNamespace, CredentialName(name), name)
		}
		if err != nil {
			return nil, nil, err
		}
		if configs[name], err = clientcmd.RESTConfigFromKubeConfig(secret.Data[credentialKey]); err != nil {
			return nil, nil, fmt.Errorf("cluster %s: %w", name, err)
		}
	}
	return configs, delisted, nil
}
