package stationidentity

import (
	"context"
	"errors"
	"fmt"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const (
	memberServiceAccountNS  = "service-account-namespace"
	memberServiceAccount    = "service-account-name"
	memberServiceAccountUID = "service-account-uid"
	memberAudience          = "audience"
)

// KubernetesClusterRegistry resolves a requested cluster ID only through the
// management API's Cluster object and its dedicated credential Secret.
type KubernetesClusterRegistry struct {
	Management      dynamic.Interface
	Core            kubernetes.Interface
	CredentialsNS   string
	NewMemberClient func(kubeconfig []byte) (kubernetes.Interface, error)

	clients memberclient.Cache
}

func NewKubernetesClusterRegistry(management dynamic.Interface, core kubernetes.Interface, credentialsNamespace string) *KubernetesClusterRegistry {
	return &KubernetesClusterRegistry{
		Management: management, Core: core, CredentialsNS: credentialsNamespace,
		NewMemberClient: newMemberKubernetesClient,
	}
}

func (r *KubernetesClusterRegistry) Reader(ctx context.Context, clusterID string) (IdentityReader, error) {
	return r.registered(ctx, clusterID)
}

// MemberClient returns the client of a registered cluster.
func (r *KubernetesClusterRegistry) MemberClient(ctx context.Context, clusterID string) (kubernetes.Interface, error) {
	reader, err := r.registered(ctx, clusterID)
	return reader.client, err
}

// registered is the cluster's registration and the client its credential Secret makes.
func (r *KubernetesClusterRegistry) registered(ctx context.Context, clusterID string) (registeredReader, error) {
	cluster, err := typedobject.Get[rlarkv1alpha1.Cluster](ctx, r.Management.Resource(RLarkClusterGVR), clusterID)
	if apierrors.IsNotFound(err) {
		return registeredReader{}, ErrClusterNotRegistered
	}
	if err != nil {
		return registeredReader{}, fmt.Errorf("read registered Cluster: %w", err)
	}
	if cluster.Spec.Delisted {
		return registeredReader{}, ErrClusterNotRegistered
	}

	secretName := memberclient.SecretName(clusterID)
	secret, err := r.Core.CoreV1().Secrets(r.CredentialsNS).Get(ctx, secretName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return registeredReader{}, ErrClusterNotRegistered
	}
	if err != nil {
		return registeredReader{}, fmt.Errorf("read member credential Secret: %w", err)
	}
	kubeconfig, err := memberclient.Kubeconfig(secret, clusterID)
	if err != nil {
		return registeredReader{}, err
	}
	data := secret.Data
	reg := Registration{
		ClusterID: clusterID, Namespace: string(data[memberServiceAccountNS]),
		ServiceAccount: string(data[memberServiceAccount]), ServiceAccountUID: string(data[memberServiceAccountUID]),
		Audience: string(data[memberAudience]),
	}
	if reg.Namespace == "" || reg.ServiceAccount == "" || reg.ServiceAccountUID == "" || reg.Audience == "" {
		return registeredReader{}, errors.New("member credential Secret is incomplete")
	}
	client, err := r.clients.Client(clusterID, kubeconfig, r.NewMemberClient)
	if err != nil {
		return registeredReader{}, fmt.Errorf("create registered member client: %w", err)
	}
	return registeredReader{registration: reg, client: client}, nil
}

// OwnsNamespaceAlone says that the Cluster clusterID has the agent namespace, and no other Cluster claims it.
func OwnsNamespaceAlone(clusters []rlarkv1alpha1.Cluster, clusterID, namespace string) bool {
	owned := false
	for _, cluster := range clusters {
		if cluster.Spec.AgentNamespace != namespace {
			continue
		}
		if cluster.Name != clusterID {
			return false
		}
		owned = true
	}
	return owned
}

func newMemberKubernetesClient(kubeconfig []byte) (kubernetes.Interface, error) {
	config, err := memberclient.RESTConfig(kubeconfig, 10*time.Second)
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(config)
}
