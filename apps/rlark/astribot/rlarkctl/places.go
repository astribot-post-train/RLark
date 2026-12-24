package rlarkctl

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sync"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// cluster is what the commands read of a cluster in the list.
type cluster struct {
	ID        string `json:"id"`
	Namespace string `json:"agentNamespace"`
}

// readOnce keeps a list that a command looks several of its targets up in. A read that failed is made again.
type readOnce[T any] struct {
	reading sync.Mutex
	done    bool
	rows    []T
}

func (r *readOnce[T]) get(ctx context.Context, c *client, address string) ([]T, error) {
	r.reading.Lock()
	defer r.reading.Unlock()
	if r.done {
		return r.rows, nil
	}
	rows, err := readList[T](ctx, c, address, nil, items)
	r.rows, r.done = rows, err == nil
	return rows, err
}

func (c *client) knownNodes(ctx context.Context) ([]rlark.Node, error) {
	return c.nodes.get(ctx, c, nodes)
}

func (c *client) knownClusters(ctx context.Context) ([]cluster, error) {
	return c.clusters.get(ctx, c, clusters)
}

// clusterNamespace is the management namespace of a cluster's Nodes.
func (c *client) clusterNamespace(ctx context.Context, id string) (string, error) {
	known, err := c.knownClusters(ctx)
	if err != nil {
		return "", err
	}
	at := slices.IndexFunc(known, func(one cluster) bool { return one.ID == id })
	if at < 0 || known[at].Namespace == "" {
		return "", fmt.Errorf("there is no cluster %s with Nodes", id)
	}
	return known[at].Namespace, nil
}

// place is where a Node is: its management namespace, its cluster and the UID of its machine's Node there.
type place struct{ namespace, cluster, uid string }

// place finds the Node a command names. The namespace or the cluster, if one is given, says which Node of several of
// the name.
func (c *client) place(ctx context.Context, name, namespace, clusterID string) (place, error) {
	listed, err := c.knownNodes(ctx)
	if err != nil {
		return place{}, err
	}
	if namespace == "" && clusterID != "" {
		if namespace, err = c.clusterNamespace(ctx, clusterID); err != nil {
			return place{}, err
		}
	}
	node, err := nodeNamed(listed, name, namespace)
	if err != nil {
		return place{}, err
	}
	at := place{namespace: node.Namespace, uid: string(node.Status.KubernetesNodeUID)}
	known, err := c.knownClusters(ctx)
	if err != nil {
		return place{}, err
	}
	for _, one := range known {
		if one.Namespace == at.namespace {
			at.cluster = one.ID
		}
	}
	return at, nil
}

// nodeNamed is the Node of a name in a list of them, in the namespace given or whichever it is in.
func nodeNamed(listed []rlark.Node, name, namespace string) (rlark.Node, error) {
	var found []rlark.Node
	namespaces := []string{}
	for _, node := range listed {
		if node.Name == name && (namespace == "" || node.Namespace == namespace) {
			found = append(found, node)
			namespaces = append(namespaces, node.Namespace)
		}
	}
	if len(found) != 1 {
		return rlark.Node{}, fmt.Errorf("%d Nodes are named %s %v: give --namespace or --cluster-id, whichever the command has", len(found), name, namespaces)
	}
	return found[0], nil
}

// nodeAddress is a Node's in the API.
func nodeAddress(name, namespace string) string {
	return withQuery(nodes+"/"+url.PathEscape(name), url.Values{"namespace": {namespace}})
}

func (c *client) node(ctx context.Context, name, namespace string) (rlark.Node, error) {
	return read[rlark.Node](ctx, c, nodeAddress(name, namespace))
}
