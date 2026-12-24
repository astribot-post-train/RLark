package stationidentity

import (
	"context"
	"sync"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// keyCache is a map by WireGuard public key, as last listed. Every node asks
// every 30 s, so it is listed once for all of them: again after 30 s, or after
// 5 s when a key is asked for that the map does not have, which is how a node
// that has just enrolled looks.
type keyCache[V any] struct {
	list func(context.Context) (map[string]V, error)
	Now  func() time.Time

	mu     sync.Mutex
	byKey  map[string]V
	listed time.Time
}

// KeyIndex is the objects of one kind by the key in their status; DeclaredKeys
// the nodes the SiteNetwork declares with their key (a new site's machines,
// which have their tunnel before they redeem a code), as "<cluster>/<node>".
type (
	KeyIndex     = keyCache[*unstructured.Unstructured]
	DeclaredKeys = keyCache[string]
)

// Lookup returns the map by key. The map is not written to again.
func (x *keyCache[V]) Lookup(ctx context.Context, keys ...string) (map[string]V, error) {
	now := clock(x.Now)
	x.mu.Lock()
	defer x.mu.Unlock()
	age := now.Sub(x.listed)
	for _, key := range keys {
		if _, found := x.byKey[key]; !found && age > 5*time.Second {
			age = time.Minute
		}
	}
	if age > 30*time.Second {
		byKey, err := x.list(ctx)
		if err != nil {
			return nil, err
		}
		x.byKey, x.listed = byKey, now
	}
	return x.byKey, nil
}

// objectsByKey indexes the objects keep says speak for their key (an
// enrollment that was rejected leaves its key behind).
func objectsByKey(client dynamic.Interface, resource schema.GroupVersionResource, keep func(*unstructured.Unstructured) bool) *KeyIndex {
	return &KeyIndex{list: func(ctx context.Context) (map[string]*unstructured.Unstructured, error) {
		list, err := client.Resource(resource).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		objects := map[string]*unstructured.Unstructured{}
		for i := range list.Items {
			if keep(&list.Items[i]) {
				objects[nestedString(&list.Items[i], "status", "publicKey")] = &list.Items[i]
			}
		}
		return objects, nil
	}}
}

// EnrolledKeys indexes the NetworkEnrollments that are Enrolled.
func EnrolledKeys(client dynamic.Interface) *KeyIndex {
	return objectsByKey(client, NetworkEnrollmentGVR, isEnrolled)
}

func isEnrolled(enrollment *unstructured.Unstructured) bool {
	return nestedString(enrollment, "status", "phase") == "Enrolled"
}

// memberName is how a node is named among its peers' observations: "<cluster>/<name>" of its enrollment or admission.
func memberName(object *unstructured.Unstructured) string {
	return nestedString(object, "spec", "clusterID") + "/" + object.GetName()
}

// AdmittedKeys indexes the NodeAdmissions that hold a document: those of
// machines that have redeemed their code and have not enrolled yet.
func AdmittedKeys(client dynamic.Interface) *KeyIndex {
	return objectsByKey(client, NodeAdmissionGVR, func(admission *unstructured.Unstructured) bool {
		return nestedString(admission, "status", "config") != ""
	})
}

// DeclaredNodeKeys indexes the nodes the SiteNetwork declares with their key.
func DeclaredNodeKeys(client dynamic.Interface) *DeclaredKeys {
	return &DeclaredKeys{list: func(ctx context.Context) (map[string]string, error) {
		network, err := ReadSiteNetwork(ctx, client)
		if err != nil {
			return nil, err
		}
		names := map[string]string{}
		for _, node := range typed[v1alpha1.SiteNetwork](network.Object).Spec.Nodes {
			if node.PublicKey != "" {
				names[node.PublicKey] = node.ClusterID + "/" + node.NodeName
			}
		}
		return names, nil
	}}
}
