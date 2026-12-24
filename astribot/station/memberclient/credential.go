package memberclient

import (
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

// A member cluster's credential is a Secret of the management plane: the Gateway writes it when it registers the
// cluster; Station API and station-controller find it by the same name and check whose it is by the same annotation.
const (
	KubeconfigKey       = "kubeconfig"
	ClusterIDAnnotation = "station.rlark.io/cluster-id"
)

// SecretName is deterministic but does not expose arbitrary cluster IDs in names.
func SecretName(clusterID string) string {
	digest := sha256.Sum256([]byte(clusterID))
	return "station-member-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:10]))
}

// Kubeconfig is the kubeconfig a cluster's credential Secret holds, which has to be that cluster's.
func Kubeconfig(secret *corev1.Secret, clusterID string) ([]byte, error) {
	if secret.Annotations[ClusterIDAnnotation] != clusterID {
		return nil, errors.New("member credential Secret ownership does not match the registered cluster")
	}
	kubeconfig := secret.Data[KubeconfigKey]
	if len(kubeconfig) == 0 {
		return nil, errors.New("member credential Secret has no kubeconfig data")
	}
	return kubeconfig, nil
}

// Cache keeps one client per cluster, in memory only, until the cluster's kubeconfig changes.
type Cache struct {
	mu      sync.Mutex
	clients map[string]cachedClient
}

type cachedClient struct {
	digest [sha256.Size]byte
	client kubernetes.Interface
}

// Client is the cluster's client for this kubeconfig, made with create when the one kept is of another.
func (c *Cache) Client(
	clusterID string, kubeconfig []byte, create func([]byte) (kubernetes.Interface, error),
) (kubernetes.Interface, error) {
	digest := sha256.Sum256(kubeconfig)
	c.mu.Lock()
	defer c.mu.Unlock()
	if kept, ok := c.clients[clusterID]; ok && kept.digest == digest {
		return kept.client, nil
	}
	client, err := create(kubeconfig)
	if err != nil {
		return nil, err
	}
	if c.clients == nil {
		c.clients = map[string]cachedClient{}
	}
	c.clients[clusterID] = cachedClient{digest: digest, client: client}
	return client, nil
}
