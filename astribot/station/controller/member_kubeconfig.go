package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rlinf/rlark/astribot/station/memberclient"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// memberAPITimeout bounds one request to a member cluster API. A node
// operation waits on that API (the reset pod, the Node delete, the
// verification); without a bound, an API endpoint that is itself the
// node being removed leaves the operation Running forever instead of
// recording a Blocked condition.
const memberAPITimeout = 30 * time.Second

// SecretKubeconfigSource reads verified member credentials from the management API.
// It never reads a host path or writes credentials to disk.
type SecretKubeconfigSource struct {
	Reader    client.Reader
	Namespace string
}

func (s SecretKubeconfigSource) Kubeconfig(ctx context.Context, clusterID string) ([]byte, error) {
	secret := &corev1.Secret{}
	key := types.NamespacedName{Namespace: s.Namespace, Name: memberclient.SecretName(clusterID)}
	if err := s.Reader.Get(ctx, key, secret); err != nil {
		return nil, fmt.Errorf("read member kubeconfig Secret: %w", err)
	}
	if secret.Annotations[memberclient.ClusterIDAnnotation] != clusterID {
		return nil, errors.New("member kubeconfig Secret ownership does not match the registered cluster")
	}
	data := secret.Data[memberclient.KubeconfigKey]
	if len(data) == 0 {
		return nil, errors.New("member kubeconfig Secret has no kubeconfig data")
	}
	return append([]byte(nil), data...), nil
}

type MemberKubeconfigSource interface {
	Kubeconfig(context.Context, string) ([]byte, error)
}

// KubeconfigNodeReader makes and keeps the clients of the member clusters' APIs, TLS-verified by client-go, from the
// kubeconfigs its source reads from the management Secrets.
type KubeconfigNodeReader struct {
	source  MemberKubeconfigSource
	clients memberclient.Cache
}

func NewKubeconfigNodeReader(source MemberKubeconfigSource) *KubeconfigNodeReader {
	return &KubeconfigNodeReader{source: source}
}

// Client resolves a verified member API client and refreshes it on credential rotation.
func (r *KubeconfigNodeReader) Client(ctx context.Context, clusterID string) (kubernetes.Interface, error) {
	kubeconfig, err := r.source.Kubeconfig(ctx, clusterID)
	if err != nil {
		return nil, fmt.Errorf("resolve member Kubernetes credentials: %w", err)
	}
	return r.clients.Client(clusterID, kubeconfig, newMemberClient)
}

func newMemberClient(kubeconfig []byte) (kubernetes.Interface, error) {
	config, err := memberclient.RESTConfig(kubeconfig, memberAPITimeout, "invalid kubeconfig")
	if err != nil {
		return nil, fmt.Errorf("member kubeconfig is not supported: %w", err)
	}
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create member Kubernetes client: %w", err)
	}
	return client, nil
}
