package controller

import (
	"context"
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

// MemberClients makes and keeps the clients of the member clusters' APIs, TLS-verified by client-go, from the
// credentials in the management Secrets of Namespace. It never reads a host path or writes credentials to disk.
type MemberClients struct {
	Reader    client.Reader
	Namespace string
	clients   memberclient.Cache
}

func (m *MemberClients) kubeconfig(ctx context.Context, clusterID string) ([]byte, error) {
	secret := &corev1.Secret{}
	key := types.NamespacedName{Namespace: m.Namespace, Name: memberclient.SecretName(clusterID)}
	if err := m.Reader.Get(ctx, key, secret); err != nil {
		return nil, fmt.Errorf("read member kubeconfig Secret: %w", err)
	}
	return memberclient.Kubeconfig(secret, clusterID)
}

// Client resolves a verified member API client and refreshes it on credential rotation.
func (m *MemberClients) Client(ctx context.Context, clusterID string) (kubernetes.Interface, error) {
	kubeconfig, err := m.kubeconfig(ctx, clusterID)
	if err != nil {
		return nil, fmt.Errorf("resolve member Kubernetes credentials: %w", err)
	}
	return m.clients.Client(clusterID, kubeconfig, newMemberClient)
}

func newMemberClient(kubeconfig []byte) (kubernetes.Interface, error) {
	config, err := memberclient.RESTConfig(kubeconfig, memberAPITimeout)
	if err != nil {
		return nil, fmt.Errorf("member kubeconfig is not supported: %w", err)
	}
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create member Kubernetes client: %w", err)
	}
	return client, nil
}
