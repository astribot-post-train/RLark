package stationidentity

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	stationnetwork "github.com/rlinf/rlark/astribot/station/network"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// KeyIndex is the holders of one kind by their key; DeclaredKeys
// the nodes the SiteNetwork declares with their key (a new site's machines,
// which have their tunnel before they redeem a code), as "<cluster>/<node>".
type (
	KeyIndex     = keyCache[*KeyHolder]
	DeclaredKeys = keyCache[string]
)

// Lookup returns the map by key. The map is not written to again.
func (x *keyCache[V]) Lookup(ctx context.Context, keys ...string) (map[string]V, error) {
	now := x.Now()
	x.mu.Lock()
	defer x.mu.Unlock()
	lacksOne := slices.ContainsFunc(keys, func(key string) bool {
		_, found := x.byKey[key]
		return !found
	})
	age := now.Sub(x.listed)
	if age > 30*time.Second || (lacksOne && age > 5*time.Second) {
		byKey, err := x.list(ctx)
		if err != nil {
			return nil, err
		}
		x.byKey, x.listed = byKey, now
	}
	return x.byKey, nil
}

// KeyHolder is the enrollment or the admission that speaks for a node's key, with the document its status holds.
type KeyHolder struct {
	// enrolled tells an enrollment from the admission of a machine that has not enrolled yet.
	enrolled                      bool
	namespace, name, clusterID    string
	publicKey, config, configHash string
	// hubSite is the site of an enrolled Hub, "" of any other node.
	hubSite string
}

// member is how a node is named among its peers' observations: "<cluster>/<name>" of its enrollment or admission.
func (h *KeyHolder) member() string { return h.clusterID + "/" + h.name }

// enrolledHolder is the holder an enrollment is; nil when it is not Enrolled (one that was rejected leaves its key
// behind).
func enrolledHolder(enrollment *v1alpha1.NetworkEnrollment) *KeyHolder {
	status := enrollment.Status
	if status.Phase != v1alpha1.NetworkEnrollmentEnrolled {
		return nil
	}
	holder := &KeyHolder{
		enrolled: true, namespace: enrollment.Namespace, name: enrollment.Name, clusterID: enrollment.Spec.ClusterID,
		publicKey: status.PublicKey, config: status.Config, configHash: status.ConfigHash,
	}
	if status.Role == string(stationnetwork.RoleHub) {
		holder.hubSite = status.Site
	}
	return holder
}

// admittedHolder is the holder an admission is; nil when it has no document, which only the admission of a machine
// that has redeemed its code and has not enrolled yet has.
func admittedHolder(admission *v1alpha1.NodeAdmission) *KeyHolder {
	status := admission.Status
	if status.Config == "" {
		return nil
	}
	return &KeyHolder{
		namespace: admission.Namespace, name: admission.Name, clusterID: admission.Spec.ClusterID,
		publicKey: status.PublicKey, config: status.Config, configHash: status.ConfigHash,
	}
}

// holdersByKey indexes the objects of a resource that are holders, by their key.
func holdersByKey[T any](client dynamic.Interface, resource schema.GroupVersionResource, holderOf func(*T) *KeyHolder) *KeyIndex {
	return &KeyIndex{Now: time.Now, list: func(ctx context.Context) (map[string]*KeyHolder, error) {
		list, err := client.Resource(resource).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		holders := map[string]*KeyHolder{}
		for i := range list.Items {
			if holder := holderOf(typed[T](list.Items[i].Object)); holder != nil {
				holders[holder.publicKey] = holder
			}
		}
		return holders, nil
	}}
}

// EnrolledKeys indexes the NetworkEnrollments that are Enrolled.
func EnrolledKeys(client dynamic.Interface) *KeyIndex {
	return holdersByKey(client, NetworkEnrollmentGVR, enrolledHolder)
}

// AdmittedKeys indexes the NodeAdmissions that hold a document.
func AdmittedKeys(client dynamic.Interface) *KeyIndex {
	return holdersByKey(client, NodeAdmissionGVR, admittedHolder)
}

// DeclaredNodeKeys indexes the nodes the SiteNetwork declares with their key.
func DeclaredNodeKeys(client dynamic.Interface) *DeclaredKeys {
	return &DeclaredKeys{Now: time.Now, list: func(ctx context.Context) (map[string]string, error) {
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
