// Package keyindex finds the node a WireGuard public key is of: its enrollment, its admission or its declaration in the
// SiteNetwork.
package keyindex

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	stationnetwork "github.com/rlinf/rlark/astribot/station/network"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// Index is the holders of one kind by their WireGuard public key, as last listed. Every node asks every 30 s, so they are
// listed once for all of them: again after 30 s, or after 5 s when a key is asked for that the index does not have, as a
// node's that has just enrolled.
type Index struct {
	list func(context.Context) (map[string]*Holder, error)
	Now  func() time.Time

	mu     sync.Mutex
	byKey  map[string]*Holder
	listed time.Time
}

// Lookup returns the holders by key. The map is not written to again.
func (x *Index) Lookup(ctx context.Context, keys ...string) (map[string]*Holder, error) {
	now := x.Now()
	x.mu.Lock()
	defer x.mu.Unlock()
	lacksOne := slices.ContainsFunc(keys, func(key string) bool { return x.byKey[key] == nil })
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

// Holder is what speaks for a node's key: its enrollment or its admission, with the document that one's status holds, or
// the SiteNetwork's declaration of the node, which has none.
type Holder struct {
	// Enrolled tells an enrollment from the admission of a machine that has not enrolled yet.
	Enrolled                      bool
	Namespace, Name, ClusterID    string
	PublicKey, Config, ConfigHash string
	// HubSite is the site of an enrolled Hub, "" of any other node.
	HubSite string
}

// Member is how a node is named among its peers' observations: "<cluster>/<name>" of its enrollment or admission.
func (h *Holder) Member() string { return h.ClusterID + "/" + h.Name }

// EnrolledHolder is the holder an Enrolled enrollment is.
func EnrolledHolder(enrollment *v1alpha1.NetworkEnrollment) *Holder {
	status := enrollment.Status
	holder := &Holder{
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
func admittedHolder(admission *v1alpha1.NodeAdmission) *Holder {
	status := admission.Status
	if status.Config == "" {
		return nil
	}
	return &Holder{
		Namespace: admission.Namespace, Name: admission.Name, ClusterID: admission.Spec.ClusterID,
		PublicKey: status.PublicKey, Config: status.Config, ConfigHash: status.ConfigHash,
	}
}

// holdersByKey indexes the objects of a resource that are holders, by their key.
func holdersByKey[T any](client dynamic.Interface, resource schema.GroupVersionResource, holderOf func(*T) *Holder) *Index {
	return &Index{Now: time.Now, list: func(ctx context.Context) (map[string]*Holder, error) {
		objects, err := typedobject.List[T](ctx, client.Resource(resource), metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		holders := map[string]*Holder{}
		for i := range objects {
			if holder := holderOf(&objects[i]); holder != nil {
				holders[holder.PublicKey] = holder
			}
		}
		return holders, nil
	}}
}

// Enrolled indexes the NetworkEnrollments that are Enrolled: one that was rejected leaves its key behind.
func Enrolled(client dynamic.Interface) *Index {
	return holdersByKey(client, stationidentity.NetworkEnrollmentGVR, func(enrollment *v1alpha1.NetworkEnrollment) *Holder {
		if enrollment.Status.Phase != v1alpha1.NetworkEnrollmentEnrolled {
			return nil
		}
		return EnrolledHolder(enrollment)
	})
}

// Admitted indexes the NodeAdmissions that hold a document.
func Admitted(client dynamic.Interface) *Index {
	return holdersByKey(client, stationidentity.NodeAdmissionGVR, admittedHolder)
}

// Declared indexes the nodes the SiteNetwork declares with their key: a new site's machines, which have their tunnel before
// they redeem a code.
func Declared(client dynamic.Interface) *Index {
	return &Index{Now: time.Now, list: func(ctx context.Context) (map[string]*Holder, error) {
		network, err := stationidentity.SiteNetworkOrEmpty(ctx, client)
		if err != nil {
			return nil, err
		}
		holders := map[string]*Holder{}
		for _, node := range network.Spec.Nodes {
			if node.PublicKey != "" {
				holders[node.PublicKey] = &Holder{Name: node.NodeName, ClusterID: node.ClusterID, PublicKey: node.PublicKey}
			}
		}
		return holders, nil
	}}
}
