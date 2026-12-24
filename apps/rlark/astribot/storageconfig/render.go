package storageconfig

// Rendering a storage declaration into what the distribution controllers
// apply. A storage has one primary Replication declaration, which holds the
// stored declaration and reaches every cluster that mounts it through the
// storage's default endpoint, and one endpoint declaration per cluster that
// mounts it through an endpoint of its own. Each declaration delivers, to each
// of its clusters:
//
//   - the storage's View (ConfigMap <id>-storage in the cluster's namespace of
//     the management plane), which Job and Addon volumes are resolved against;
//   - a Delivery of one StorageClass per mount profile to the cluster itself:
//     rclone's, with its Secret, for object storage and SMB; the node
//     directory driver's (apps/rlark/astribot/nodepath) for a host-path storage.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	v1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"

	"github.com/rlinf/rlark/apps/rlark/astribot/nodepath"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
)

// storageProfileClass is one StorageClass of a storage: the one a volume gets
// when it chooses the profile.
type storageProfileClass struct {
	Profile      string
	Name         string
	Secret       string
	MountOptions []string
	Backend      map[string]string
}

// storageOwnProfile is the profile of a volume that names none.
func storageOwnProfile(stored StoredClass) string {
	if stored.Type == storageref.TypeS3 {
		return stored.MountProfile
	}
	return storageref.ProfileDefault
}

// storageProfileClasses lists a storage's StorageClasses. The storage's own
// profile keeps the class sc-<id> it always had; every other profile is
// sc-<id>-<profile>; the own profile comes first.
func storageProfileClasses(id string, stored StoredClass) ([]storageProfileClass, error) {
	own := storageOwnProfile(stored)
	classes := []storageProfileClass{{Profile: own, Name: id, Secret: id + "-secret"}}
	for _, profile := range storageref.Profiles(stored.Type) {
		if profile != own {
			name := id + "-" + profile
			classes = append(classes, storageProfileClass{Profile: profile, Name: name, Secret: name + "-secret"})
		}
	}
	for i := range classes {
		class := &classes[i]
		switch stored.Type {
		case storageref.TypeHostPath:
			// The node plugin binds the directory read-only for the read profile.
		case storageref.TypeSMB:
			// An SMB storage has no mount options of its own; a relayed host-path storage has the relay's.
			class.MountOptions = append(slices.Clone(smbMountOptions), stored.MountOptions...)
			if class.Profile == storageref.ProfileRead {
				class.MountOptions = append(class.MountOptions, "read-only=true")
			}
		case storageref.TypeS3:
			// The stored cache mode is the one the storage's own profile resolved to.
			cacheMode := ""
			if class.Profile == own {
				cacheMode = stored.VFSCacheMode
			}
			var err error
			if class.MountOptions, class.Backend, _, err = ResolveS3MountOptions(class.Profile, cacheMode, stored.MountOptions); err != nil {
				return nil, err
			}
		}
	}
	return classes, nil
}

// View is what every cluster of the storage resolves volumes against.
func View(id string, stored StoredClass) (storageref.View, error) {
	view := storageref.View{Name: stored.Name, Type: stored.Type, DefaultProfile: storageOwnProfile(stored)}
	if stored.Type == storageref.TypeHostPath {
		// The nodes the driver's node plugin found to have it.
		view.NodeSelector = map[string]string{nodepath.NodeLabel(id): "true"}
	}
	classes, err := storageProfileClasses(id, stored)
	if err != nil {
		return storageref.View{}, err
	}
	view.StorageClasses = make(map[string]string, len(classes))
	for _, class := range classes {
		view.StorageClasses[class.Profile] = class.Name
	}
	return view, nil
}

// storageMountEndpoint is the endpoint the cluster's rclone mounts use.
func storageMountEndpoint(stored StoredClass, cluster string) string {
	return cmp.Or(stored.ClusterMountEndpoints[cluster], stored.MountEndpoint, stored.Endpoint)
}

// newStorageClass is what the StorageClasses of both drivers have in common.
func newStorageClass(stored StoredClass, class storageProfileClass) storagev1.StorageClass {
	annotations := map[string]string{DescriptionAnnotation: stored.Description, ProfileAnnotation: class.Profile}
	if problems := validation.IsValidLabelValue(stored.Name); len(problems) == 0 {
		annotations[NameAnnotation] = stored.Name
	}
	return storagev1.StorageClass{
		TypeMeta:   metav1.TypeMeta{APIVersion: "storage.k8s.io/v1", Kind: "StorageClass"},
		ObjectMeta: metav1.ObjectMeta{Name: class.Name, Labels: map[string]string{"controller": "rlark"}, Annotations: annotations},
		// Delete removes the PersistentVolume object with its claim; neither
		// driver's DeleteVolume touches the data. Retain left one Released
		// volume per Task per submission.
		ReclaimPolicy: ptr.To(v1.PersistentVolumeReclaimDelete),
	}
}

// hostPathStorageClass is a class of the node directory driver. Its claim
// binds once its Pod is scheduled on a node that has the directory.
func hostPathStorageClass(id string, stored StoredClass, class storageProfileClass) storagev1.StorageClass {
	storageClass := newStorageClass(stored, class)
	storageClass.Labels[nodepath.StorageIDLabel] = id
	storageClass.Provisioner = nodepath.Name
	storageClass.VolumeBindingMode = ptr.To(storagev1.VolumeBindingWaitForFirstConsumer)
	storageClass.Parameters = map[string]string{nodepath.ParameterRoot: stored.Path}
	if stored.FSType != "" {
		storageClass.Parameters[nodepath.ParameterFSType] = stored.FSType
	}
	if class.Profile == storageref.ProfileRead {
		storageClass.Parameters[nodepath.ParameterReadOnly] = "true"
	}
	return storageClass
}

// storageDelivery renders the Delivery of a storage's StorageClasses to one
// cluster: rclone's, with the remote reaching the storage through
// mountEndpoint, or for a host-path storage the node directory driver's.
func storageDelivery(id string, stored StoredClass, mountEndpoint string) (v1.Secret, error) {
	classes, err := storageProfileClasses(id, stored)
	if err != nil {
		return v1.Secret{}, err
	}
	var manifests []any
	if stored.Type == storageref.TypeHostPath {
		for _, class := range classes {
			manifests = append(manifests, hostPathStorageClass(id, stored, class))
		}
		return storageDeliverySecret(id, manifests)
	}
	remote, err := renderRcloneRemote(stored, mountEndpoint)
	if err != nil {
		return v1.Secret{}, err
	}
	for _, class := range classes {
		manifests = append(manifests, rcloneSecret(class, remote), rcloneStorageClass(stored, class, remote))
	}
	return storageDeliverySecret(id, manifests)
}

var applyPolicy = distribution.ApplyPolicy{Mode: "ServerSideApply", ConflictPolicy: "Fail", DeletionPolicy: "Delete"}

// storageDeliverySecret wraps a storage's manifests for one cluster.
func storageDeliverySecret(id string, manifests []any) (v1.Secret, error) {
	storageManifests, err := yaml.Marshal(manifests)
	if err != nil {
		return v1.Secret{}, fmt.Errorf("marshal storage class manifests: %w", err)
	}
	deliveryConfig := distribution.Config{Apply: applyPolicy}
	deliveryConfig.Security.AllowClusterScoped = true
	deliveryConfigYAML, err := yaml.Marshal(deliveryConfig)
	if err != nil {
		return v1.Secret{}, fmt.Errorf("marshal delivery config: %w", err)
	}
	return v1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name:   DeliveryName(id),
			Labels: map[string]string{DeliveryLabel: "true"},
		},
		Type: distribution.DeliverySecretType,
		Data: map[string][]byte{"config": deliveryConfigYAML, "manifests": storageManifests},
	}, nil
}

func storageViewConfigMap(id string, view storageref.View) (v1.ConfigMap, error) {
	data, err := json.Marshal(view)
	if err != nil {
		return v1.ConfigMap{}, fmt.Errorf("marshal storage view: %w", err)
	}
	return v1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{Name: storageref.ViewConfigMapName(id), Labels: map[string]string{storageref.ViewLabel: "true"}},
		Data:       map[string]string{storageref.ViewKey: string(data)},
	}, nil
}

// replicationTarget is the clusters one declaration delivers a storage to, all
// through the same mount endpoint.
type replicationTarget struct {
	clusters      []string
	mountEndpoint string
}

// storageReplication renders one Replication declaration delivering the
// storage to the target; meta names and labels the declaration.
func storageReplication(meta metav1.ObjectMeta, id string, stored StoredClass, target replicationTarget) (*v1.Secret, error) {
	if stored.Type == storageref.TypeHostPath && target.mountEndpoint != "" {
		stored = relayed(stored, target.mountEndpoint)
	}
	view, err := View(id, stored)
	if err != nil {
		return nil, err
	}
	viewConfigMap, err := storageViewConfigMap(id, view)
	if err != nil {
		return nil, err
	}
	// The Delivery comes first: the distribution engine applies in order.
	delivery, err := storageDelivery(id, stored, target.mountEndpoint)
	if err != nil {
		return nil, err
	}
	manifest, err := yaml.Marshal([]any{delivery, viewConfigMap})
	if err != nil {
		return nil, fmt.Errorf("marshal replication manifests: %w", err)
	}
	config := distribution.Config{Apply: applyPolicy}
	config.Targets.Namespaces = &distribution.GlobSelector{Include: target.clusters, Exclude: []string{apis.Namespace}}
	configYAML, err := yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshal replication config: %w", err)
	}
	return &v1.Secret{
		ObjectMeta: meta,
		Type:       distribution.ReplicationSecretType,
		Data:       map[string][]byte{"config": configYAML, "manifests": manifest},
	}, nil
}

// RenderReplication renders the primary declaration: the
// stored declaration, delivered to the clusters that use the default endpoint.
func RenderReplication(namespace, id string, stored StoredClass) (*v1.Secret, error) {
	clusters := make([]string, 0, len(stored.Clusters))
	for _, cluster := range stored.Clusters {
		if _, own := stored.ClusterMountEndpoints[cluster]; !own {
			clusters = append(clusters, cluster)
		}
	}
	if len(clusters) == 0 {
		// The engine refuses an empty include, and would then not prune what the primary delivered before every
		// cluster had an endpoint of its own. An excluded namespace matches nothing.
		clusters = []string{apis.Namespace}
	}
	meta := metav1.ObjectMeta{Name: ReplicationName(id), Namespace: namespace, Labels: map[string]string{ReplicationLabel: "true"}}
	secret, err := storageReplication(meta, id, stored, replicationTarget{clusters, storageMountEndpoint(stored, "")})
	if err != nil {
		return nil, err
	}
	storedJSON, err := json.Marshal(stored)
	if err != nil {
		return nil, fmt.Errorf("marshal storage class: %w", err)
	}
	secret.Data["storageclass"] = storedJSON
	return secret, nil
}

// RenderEndpoints renders one declaration per cluster that mounts
// the storage through an endpoint of its own, sorted by cluster.
func RenderEndpoints(namespace, id string, stored StoredClass) ([]*v1.Secret, error) {
	clusters := slices.Sorted(maps.Keys(stored.ClusterMountEndpoints))
	secrets := make([]*v1.Secret, 0, len(clusters))
	for _, cluster := range clusters {
		meta := metav1.ObjectMeta{Name: storageEndpointSecretName(id, cluster), Namespace: namespace, Labels: map[string]string{EndpointLabel: id}}
		secret, err := storageReplication(meta, id, stored, replicationTarget{[]string{cluster}, storageMountEndpoint(stored, cluster)})
		if err != nil {
			return nil, err
		}
		secrets = append(secrets, secret)
	}
	return secrets, nil
}
