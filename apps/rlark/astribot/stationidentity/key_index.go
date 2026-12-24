package stationidentity

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	stationnetwork "github.com/rlinf/rlark/astribot/station/network"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// KeyCache is a map by WireGuard public key, as last listed. Every node asks every 30 s, so it is listed once for all of
// them: again after 30 s, or after 5 s when a key is asked for that the map does not have, as a node's that has just
// enrolled.
type KeyCache[V any] struct {
	list func(context.Context) (map[string]V, error)
	Now  func() time.Time

	mu     sync.Mutex
	byKey  map[string]V
	listed time.Time
}

// KeyIndex is the holders of one kind by their key; DeclaredKeys the nodes the SiteNetwork declares with their key (a
// new site's machines, which have their tunnel before they redeem a code), as "<cluster>/<node>".
type (
	KeyIndex     = KeyCache[*KeyHolder]
	DeclaredKeys = KeyCache[string]
)

// Lookup returns the map by key. The map is not written to again.
func (x *KeyCache[V]) Lookup(ctx context.Context, keys ...string) (map[string]V, error) {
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
	// Enrolled tells an enrollment from the admission of a machine that has not enrolled yet.
	Enrolled                      bool
	Namespace, Name, ClusterID    string
	PublicKey, Config, ConfigHash string
	// HubSite is the site of an enrolled Hub, "" of any other node.
	HubSite string
}

// Member is how a node is named among its peers' observations: "<cluster>/<name>" of its enrollment or admission.
func (h *KeyHolder) Member() string { return h.ClusterID + "/" + h.Name }

// EnrolledHolder is the holder an Enrolled enrollment is.
func EnrolledHolder(enrollment *v1alpha1.NetworkEnrollment) *KeyHolder {
	status := enrollment.Status
	holder := &KeyHolder{
		Enrolled: true, Namespace: enrollment.Namespace, Name: enrollment.Name, ClusterID: enrollment.Spec.ClusterID,
		PublicKey: status.PublicKey, Config: status.Config, ConfigHash: status.ConfigHash,
	}
	if status.Role == string(stationnetwork.RoleHub) {
		holder.HubSite = status.Site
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
		Namespace: admission.Namespace, Name: admission.Name, ClusterID: admission.Spec.ClusterID,
		PublicKey: status.PublicKey, Config: status.Config, ConfigHash: status.ConfigHash,
	}
}

// holdersByKey indexes the objects of a resource that are holders, by their key.
func holdersByKey[T any](client dynamic.Interface, resource schema.GroupVersionResource, holderOf func(*T) *KeyHolder) *KeyIndex {
	return &KeyIndex{Now: time.Now, list: func(ctx context.Context) (map[string]*KeyHolder, error) {
		objects, err := typedobject.List[T](ctx, client.Resource(resource), metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		holders := map[string]*KeyHolder{}
		for i := range objects {
			if holder := holderOf(&objects[i]); holder != nil {
				holders[holder.PublicKey] = holder
			}
		}
		return holders, nil
	}}
}

// EnrolledKeys indexes the NetworkEnrollments that are Enrolled: one that was rejected leaves its key behind.
func EnrolledKeys(client dynamic.Interface) *KeyIndex {
	return holdersByKey(client, NetworkEnrollmentGVR, func(enrollment *v1alpha1.NetworkEnrollment) *KeyHolder {
		if enrollment.Status.Phase != v1alpha1.NetworkEnrollmentEnrolled {
			return nil
		}
		return EnrolledHolder(enrollment)
	})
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
		for _, node := range network.Spec.Nodes {
			if node.PublicKey != "" {
				names[node.PublicKey] = node.ClusterID + "/" + node.NodeName
			}
		}
		return names, nil
	}}
}
