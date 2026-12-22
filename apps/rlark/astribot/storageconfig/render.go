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
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"text/template"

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

// EndpointLabel marks an endpoint declaration; its value is the
// storage's id.
const EndpointLabel = "rlark.io/storageclass-endpoint"

func storageEndpointSecretName(id, cluster string) string { return id + "-at-" + cluster }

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
	if stored.Type == storageref.TypeS3 && stored.MountProfile != "" {
		return stored.MountProfile
	}
	return storageref.ProfileDefault
}

// storageProfileClasses lists a storage's StorageClasses. The storage's own
// profile keeps the class sc-<id> it always had; every other profile is
// sc-<id>-<profile>; the own profile comes first. Profiles that an old
// record's mount options cannot combine with are skipped.
func storageProfileClasses(id string, stored StoredClass) ([]storageProfileClass, error) {
	own := storageOwnProfile(stored)
	profiles := []string{own}
	for _, profile := range storageref.Profiles(stored.Type) {
		if profile != own {
			profiles = append(profiles, profile)
		}
	}
	var classes []storageProfileClass
	for _, profile := range profiles {
		class := storageProfileClass{Profile: profile, Name: id + "-" + profile, Secret: id + "-" + profile + "-secret"}
		if profile == own {
			class.Name, class.Secret = id, id+"-secret"
		}
		switch stored.Type {
		case storageref.TypeHostPath:
			// The node plugin binds the directory read-only for the read profile.
		case storageref.TypeSMB:
			// An SMB storage has no mount options of its own; a relayed host-path storage has the relay's.
			class.MountOptions = append(slices.Clone(smbMountOptions), stored.MountOptions...)
			if profile == storageref.ProfileRead {
				class.MountOptions = append(class.MountOptions, "read-only=true")
			}
		default:
			cacheMode := ""
			if profile == own {
				cacheMode = stored.VFSCacheMode
			}
			options, backend, _, err := ResolveS3MountOptions(profile, cacheMode, stored.MountOptions)
			if err != nil && profile == own {
				return nil, err
			}
			if err != nil {
				continue
			}
			class.MountOptions, class.Backend = options, backend
		}
		classes = append(classes, class)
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
	if endpoint := stored.ClusterMountEndpoints[cluster]; endpoint != "" {
		return endpoint
	}
	if stored.MountEndpoint != "" {
		return stored.MountEndpoint
	}
	return stored.Endpoint
}

// storageDelivery renders the Delivery of a storage's StorageClasses to one
// cluster: rclone's, with the remote reaching the storage through
// mountEndpoint, or for a host-path storage the node directory driver's,
// whose claim binds once its Pod is scheduled on a node that has the directory.
func storageDelivery(id string, stored StoredClass, mountEndpoint string) (v1.Secret, error) {
	classes, err := storageProfileClasses(id, stored)
	if err != nil {
		return v1.Secret{}, err
	}
	var remote rcloneRemote
	if stored.Type != storageref.TypeHostPath {
		if remote, err = renderRcloneRemote(stored, mountEndpoint); err != nil {
			return v1.Secret{}, err
		}
	}
	manifests := make([]any, 0, 2*len(classes))
	for _, class := range classes {
		annotations := map[string]string{DescriptionAnnotation: stored.Description, ProfileAnnotation: class.Profile}
		if problems := validation.IsValidLabelValue(stored.Name); len(problems) == 0 {
			annotations[NameAnnotation] = stored.Name
		}
		storageClass := storagev1.StorageClass{
			TypeMeta:   metav1.TypeMeta{APIVersion: "storage.k8s.io/v1", Kind: "StorageClass"},
			ObjectMeta: metav1.ObjectMeta{Name: class.Name, Labels: map[string]string{"controller": "rlark"}, Annotations: annotations},
			// Delete removes the PersistentVolume object with its claim; neither
			// driver's DeleteVolume touches the data. Retain left one Released
			// volume per Task per submission.
			ReclaimPolicy: ptr.To(v1.PersistentVolumeReclaimDelete),
		}
		switch stored.Type {
		case storageref.TypeHostPath:
			storageClass.Labels[nodepath.StorageIDLabel] = id
			storageClass.Provisioner, storageClass.VolumeBindingMode = nodepath.Name, ptr.To(storagev1.VolumeBindingWaitForFirstConsumer)
			storageClass.Parameters = hostPathParameters(stored, class.Profile)
			manifests = append(manifests, storageClass)
		default:
			config := remote.config
			for _, key := range slices.Sorted(maps.Keys(class.Backend)) {
				config += fmt.Sprintf("%s = %s\n", key, class.Backend[key])
			}
			storageClass.Provisioner, storageClass.VolumeBindingMode = "rclone.csi.veloxpack.io", ptr.To(storagev1.VolumeBindingImmediate)
			storageClass.AllowVolumeExpansion, storageClass.MountOptions = ptr.To(true), slices.Clone(class.MountOptions)
			storageClass.Parameters = map[string]string{
				"remote": remote.name, "remotePath": remote.path,
				"csi.storage.k8s.io/node-publish-secret-name":      class.Secret,
				"csi.storage.k8s.io/node-publish-secret-namespace": metav1.NamespaceSystem,
			}
			manifests = append(manifests, v1.Secret{
				TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
				ObjectMeta: metav1.ObjectMeta{Name: class.Secret, Namespace: metav1.NamespaceSystem, Labels: map[string]string{"controller": "rlark"}},
				StringData: map[string]string{"remote": remote.name, "remotePath": remote.path, "configData": config},
			}, storageClass)
		}
	}
	return storageDeliverySecret(id, manifests)
}

// rcloneRemote is the rclone remote a StorageClass mounts: its config
// section, remote name and path within the remote.
type rcloneRemote struct{ config, name, path string }

func renderRcloneRemote(stored StoredClass, mountEndpoint string) (rcloneRemote, error) {
	var config strings.Builder
	if stored.Type == storageref.TypeSMB {
		// rclone's smb backend only accepts an obscured password.
		pass, err := RcloneObscure(stored.Password)
		if err != nil {
			return rcloneRemote{}, fmt.Errorf("obscure smb password: %w", err)
		}
		data := struct{ Host, User, Pass, Domain string }{stored.Host, stored.Username, pass, stored.Domain}
		if err := smbSecretTmpl.Execute(&config, data); err != nil {
			return rcloneRemote{}, fmt.Errorf("render secret config: %w", err)
		}
		return rcloneRemote{config.String(), "smb", smbRemotePath(stored)}, nil
	}
	// The remote is "s3" for every class: a StorageClass's parameters are
	// immutable, and the node plugin (astribot/csi-rclone-ks3) gives each
	// published volume its own remote, so classes never share one.
	request := struct {
		Provider, Endpoint, AccessKeyId, AccessKeySecret, Region string
		PathStyle                                                bool
	}{
		Provider: stored.Provider, Endpoint: mountEndpoint, AccessKeyId: stored.AccessKeyID, AccessKeySecret: stored.AccessKey,
		Region: stored.Region, PathStyle: stored.PathStyle,
	}
	if err := ssSecretTmpl.Execute(&config, request); err != nil {
		return rcloneRemote{}, fmt.Errorf("render secret config: %w", err)
	}
	remotePath := stored.Bucket
	if stored.Prefix != "" {
		remotePath += "/" + stored.Prefix
	}
	return rcloneRemote{config.String(), "s3", remotePath}, nil
}

// hostPathParameters are the node directory driver's StorageClass parameters.
func hostPathParameters(stored StoredClass, profile string) map[string]string {
	parameters := map[string]string{nodepath.ParameterRoot: stored.Path}
	if stored.FSType != "" {
		parameters[nodepath.ParameterFSType] = stored.FSType
	}
	if profile == storageref.ProfileRead {
		parameters[nodepath.ParameterReadOnly] = "true"
	}
	return parameters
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

// ProfileAnnotation names the mount profile of a delivered StorageClass.
const ProfileAnnotation = "rlark.io/storage-profile"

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

// storageReplication renders one Replication declaration delivering the
// storage to clusters through mountEndpoint.
func storageReplication(namespace, name string, labels map[string]string, id string, stored StoredClass, clusters []string, mountEndpoint string) (*v1.Secret, error) {
	if stored.Type == storageref.TypeHostPath && mountEndpoint != "" {
		stored = relayed(stored, mountEndpoint)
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
	delivery, err := storageDelivery(id, stored, mountEndpoint)
	if err != nil {
		return nil, err
	}
	objects := []any{delivery, viewConfigMap}
	manifest, err := yaml.Marshal(objects)
	if err != nil {
		return nil, fmt.Errorf("marshal replication manifests: %w", err)
	}
	config := distribution.Config{Apply: applyPolicy}
	config.Targets.Namespaces = &distribution.GlobSelector{Include: append([]string{}, clusters...), Exclude: []string{apis.Namespace}}
	configYAML, err := yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshal replication config: %w", err)
	}
	return &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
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
	secret, err := storageReplication(namespace, ReplicationName(id), map[string]string{ReplicationLabel: "true"}, id, stored, clusters, storageMountEndpoint(stored, ""))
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
		secret, err := storageReplication(namespace, storageEndpointSecretName(id, cluster), map[string]string{EndpointLabel: id}, id, stored, []string{cluster}, storageMountEndpoint(stored, cluster))
		if err != nil {
			return nil, err
		}
		secrets = append(secrets, secret)
	}
	return secrets, nil
}

// smbPasswordLine matches the obscured SMB password in a rendered rclone
// config. rclone obscures with a random IV, so the line differs on every render.
var smbPasswordLine = regexp.MustCompile(`(?m)^(\s*pass = ).*$`)

// sameRender reports whether two Replication declarations render the same,
// so that re-rendering one stored declaration does not count as a change.
// An undecodable current declaration compares as different so the caller
// rewrites it.
func sameRender(current, desired map[string][]byte) bool {
	currentKey, ok := renderKey(current)
	if !ok {
		return false
	}
	desiredKey, ok := renderKey(desired)
	return ok && currentKey == desiredKey
}

func renderKey(data map[string][]byte) (string, bool) {
	manifests, err := yaml.YAMLToJSON(data["manifests"])
	if err != nil {
		return "", false
	}
	var objects []json.RawMessage
	if err := json.Unmarshal(manifests, &objects); err != nil {
		return "", false
	}
	// The stored fields are compared by value, not by their order in the JSON. An endpoint declaration has none.
	var fields map[string]json.RawMessage
	if len(data["storageclass"]) != 0 {
		if err := json.Unmarshal(data["storageclass"], &fields); err != nil {
			return "", false
		}
	}
	stored, _ := json.Marshal(fields)
	parts := []string{string(stored), string(data["config"])}
	for _, object := range objects {
		var delivery v1.Secret
		if err := json.Unmarshal(object, &delivery); err == nil && delivery.Type == distribution.DeliverySecretType {
			parts = append(parts, string(delivery.Data["config"]), string(smbPasswordLine.ReplaceAll(delivery.Data["manifests"], []byte("${1}*"))))
			continue
		}
		parts = append(parts, string(object))
	}
	return strings.Join(parts, "\x00"), true
}

// S3SecretTemplate is the rclone remote config rendered into the StorageClass
// Secret from a CreateStorageClassRequest.
const S3SecretTemplate = `
[s3]
type = s3
provider = {{ .Provider }}
endpoint = {{ .Endpoint }}
access_key_id = {{ .AccessKeyId }}
secret_access_key = {{ .AccessKeySecret }}
{{- if .Region }}
region = {{ .Region}}
{{- end }}
force_path_style = {{ .PathStyle }}
no_check_bucket = true
`

var ssSecretTmpl = template.Must(template.New("ss-secret").Parse(S3SecretTemplate))

// smbSecretTemplate is the rclone smb remote config. Pass must already be in
// rclone's obscured form.
const smbSecretTemplate = `
[smb]
type = smb
host = {{ .Host }}
user = {{ .User }}
pass = {{ .Pass }}
{{- if .Domain }}
domain = {{ .Domain }}
{{- end }}
`

var smbSecretTmpl = template.Must(template.New("smb-secret").Parse(smbSecretTemplate))

// smbRemotePath is the rclone path for an smb remote: "share" or "share/sub".
func smbRemotePath(stored StoredClass) string {
	if stored.SubPath == "" {
		return stored.Share
	}
	return stored.Share + "/" + stored.SubPath
}

// smbMountOptions are rclone VFS flags for the CSI mount. Writing a small file back takes many round trips, so on a
// share across the internet the rate is transfers over that time (at 44 ms, 0.8 s a file: 32 give 40 files a second),
// and each transfer is one SMB connection. buffer-size is memory per open file and per transfer.
var (
	smbMountOptions = []string{"vfs-cache-mode=writes", "dir-cache-time=5m", "attr-timeout=1m", "poll-interval=5s", "vfs-write-back=1s", "vfs-cache-max-age=10m", "buffer-size=16M", "transfers=32", "checkers=8"}
)
