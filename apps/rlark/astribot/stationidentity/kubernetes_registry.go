package stationidentity

import (
	"context"
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/rlinf/rlark/astribot/station/memberclient"
)

const (
	memberServiceAccountNS  = "service-account-namespace"
	memberServiceAccount    = "service-account-name"
	memberServiceAccountUID = "service-account-uid"
	memberAudience          = "audience"
)

type MemberClientFactory func([]byte) (kubernetes.Interface, error)

// KubernetesClusterRegistry resolves a requested cluster ID only through the
// management API's Cluster object and its dedicated credential Secret.
type KubernetesClusterRegistry struct {
	Management      dynamic.Interface
	Core            kubernetes.Interface
	CredentialsNS   string
	NewMemberClient MemberClientFactory

	clients memberclient.Cache
}

func NewKubernetesClusterRegistry(management dynamic.Interface, core kubernetes.Interface, credentialsNamespace string) *KubernetesClusterRegistry {
	return &KubernetesClusterRegistry{
		Management: management, Core: core, CredentialsNS: credentialsNamespace,
		NewMemberClient: newMemberKubernetesClient,
	}
}

func (r *KubernetesClusterRegistry) Reader(ctx context.Context, clusterID string) (IdentityReader, error) {
	reader, err := r.registered(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	return reader, nil
}

// MemberClient returns the client of a registered cluster.
func (r *KubernetesClusterRegistry) MemberClient(ctx context.Context, clusterID string) (kubernetes.Interface, error) {
	reader, err := r.registered(ctx, clusterID)
	return reader.client, err
}

// registered is the cluster's registration and the client its credential Secret makes.
func (r *KubernetesClusterRegistry) registered(ctx context.Context, clusterID string) (registeredReader, error) {
	cluster, err := r.Management.Resource(rlarkClusterGVR).Get(ctx, clusterID, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return registeredReader{}, ErrClusterNotRegistered
	}
	if err != nil {
		return registeredReader{}, fmt.Errorf("read registered Cluster: %w", err)
	}
	if delisted, _, _ := unstructured.NestedBool(cluster.Object, "spec", "delisted"); delisted {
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
	if secret.Annotations[memberclient.ClusterIDAnnotation] != clusterID {
		return registeredReader{}, errors.New("member credential Secret ownership mismatch")
	}
	data := secret.Data
	kubeconfig := data[memberclient.KubeconfigKey]
	reg := Registration{
		ClusterID: clusterID, Namespace: string(data[memberServiceAccountNS]),
		ServiceAccount: string(data[memberServiceAccount]), ServiceAccountUID: string(data[memberServiceAccountUID]),
		Audience: string(data[memberAudience]),
	}
	if len(kubeconfig) == 0 || reg.Namespace == "" || reg.ServiceAccount == "" || reg.ServiceAccountUID == "" || reg.Audience == "" {
		return registeredReader{}, errors.New("member credential Secret is incomplete")
	}
	client, err := r.clients.Client(clusterID, kubeconfig, r.NewMemberClient)
	if err != nil {
		return registeredReader{}, fmt.Errorf("create registered member client: %w", err)
	}
	return registeredReader{registration: reg, client: client}, nil
}

func newMemberKubernetesClient(kubeconfig []byte) (kubernetes.Interface, error) {
	config, err := secureMemberRESTConfig(kubeconfig)
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(config)
}

func secureMemberRESTConfig(kubeconfig []byte) (*rest.Config, error) {
	return memberclient.RESTConfig(kubeconfig, 10*time.Second, "invalid member kubeconfig")
}
