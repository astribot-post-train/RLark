package storageconfig

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
)

// ClassRequest defines the payload for creating a storage across one or more
// clusters. Type selects the storage: "s3" (default) for S3-compatible object
// storage, "smb" for an SMB/CIFS share, "hostpath" for a directory the nodes
// have mounted.
type ClassRequest struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Description string `json:"description"`

	Clusters []string `json:"clusters"`
	Type     string   `json:"type"`

	Provider        string `json:"provider"`
	Endpoint        string `json:"endpoint"`
	AccessKeyId     string `json:"access_key_id"`
	AccessKeySecret string `json:"access_key_secret"`
	Bucket          string `json:"bucket"`
	Region          string `json:"region"`
	PathStyle       bool   `json:"path_style"`
	MountEndpoint   string `json:"mount_endpoint"`
	// ClusterMountEndpoints replaces the stored per-cluster endpoints when
	// given; omitted on update keeps them.
	ClusterMountEndpoints *map[string]string `json:"cluster_mount_endpoints"`
	Prefix                string             `json:"prefix"`
	VFSCacheMode          string             `json:"vfs_cache_mode"`
	MountProfile          string             `json:"mount_profile"`
	MountOptions          *[]string          `json:"mount_options"`
	// CredentialsFrom names an existing S3 storage whose provider, endpoint,
	// region and access key a new storage uses, so that several mounts of one
	// bucket (read, archive) are declared without entering the key again.
	CredentialsFrom string `json:"credentials_from"`

	Host     string `json:"host"`
	Share    string `json:"share"`
	SubPath  string `json:"sub_path"`
	Username string `json:"username"`
	Password string `json:"password"`
	Domain   string `json:"domain"`

	Path   string `json:"path"`
	FSType string `json:"fs_type"`
}

type RequiredFieldsError struct {
	Fields []string
}

func (e *RequiredFieldsError) Error() string {
	return strings.Join(e.Fields, ", ") + " are required"
}

func requiredStorageClassFields(req ClassRequest, storageType string) []string {
	type field struct{ name, value string }
	fields := []field{{"name", req.Name}}
	switch storageType {
	case storageref.TypeS3:
		fields = append(fields, field{"bucket", req.Bucket}, field{"access_key_secret", req.AccessKeySecret})
	case storageref.TypeSMB:
		fields = append(fields, field{"host", req.Host}, field{"share", req.Share}, field{"username", req.Username}, field{"password", req.Password})
	case storageref.TypeHostPath:
		fields = append(fields, field{"path", req.Path})
	}
	var missing []string
	for _, field := range fields {
		if strings.TrimSpace(field.value) == "" {
			missing = append(missing, field.name)
		}
	}
	return missing
}

type foreignField struct {
	filled  bool
	refusal string
}

// foreignFields lists the fields a storage of the type does not take.
func foreignFields(req ClassRequest, storageType string) []foreignField {
	filled := func(value string) bool { return strings.TrimSpace(value) != "" }
	hostPathOnly := foreignField{filled(req.Path) || filled(req.FSType), "path and fs_type are only supported for host-path storage"}
	switch storageType {
	case storageref.TypeSMB:
		return []foreignField{
			hostPathOnly,
			{len(ptr.Deref(req.ClusterMountEndpoints, nil)) != 0, "cluster_mount_endpoints is only supported for S3 and host-path storage"},
			{filled(req.MountEndpoint), "mount_endpoint is only supported for S3 storage"},
			// Any mount_profile or mount_options, even an empty list, is refused:
			// an SMB storage keeps none of them.
			{filled(req.Prefix) || filled(req.VFSCacheMode) || req.MountProfile != "" || req.MountOptions != nil, "prefix and vfs_cache_mode are only supported for S3 storage"},
		}
	case storageref.TypeHostPath:
		refuse := func(name string, filled bool) foreignField {
			return foreignField{filled, name + " is not supported for host-path storage"}
		}
		return []foreignField{
			refuse("provider", filled(req.Provider)),
			refuse("endpoint", filled(req.Endpoint)),
			refuse("mount_endpoint", filled(req.MountEndpoint)),
			refuse("bucket", filled(req.Bucket)),
			refuse("prefix", filled(req.Prefix)),
			refuse("vfs_cache_mode", filled(req.VFSCacheMode)),
			refuse("mount_profile", filled(req.MountProfile)),
			refuse("mount_options", len(ptr.Deref(req.MountOptions, nil)) != 0),
			refuse("access_key_id", filled(req.AccessKeyId)),
			refuse("access_key_secret", filled(req.AccessKeySecret)),
			refuse("host", filled(req.Host)),
			refuse("share", filled(req.Share)),
			refuse("sub_path", filled(req.SubPath)),
			refuse("domain", filled(req.Domain)),
			refuse("credentials_from", filled(req.CredentialsFrom)),
		}
	}
	return []foreignField{hostPathOnly}
}

// NormalizeType maps the type a request may omit to s3.
func NormalizeType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return storageref.TypeS3
	}
	return value
}

func NormalizeClass(req ClassRequest) (StoredClass, error) {
	storageType := NormalizeType(req.Type)
	if !slices.Contains([]string{storageref.TypeS3, storageref.TypeSMB, storageref.TypeHostPath}, storageType) {
		return StoredClass{}, fmt.Errorf("unsupported storage type %q", req.Type)
	}
	if fields := requiredStorageClassFields(req, storageType); len(fields) != 0 {
		return StoredClass{}, &RequiredFieldsError{Fields: fields}
	}
	clusters, err := normalizeClusters(req.Clusters)
	if err != nil {
		return StoredClass{}, err
	}
	for _, field := range foreignFields(req, storageType) {
		if field.filled {
			return StoredClass{}, errors.New(field.refusal)
		}
	}
	stored := StoredClass{
		Version:               DeclarationVersion,
		Name:                  strings.TrimSpace(req.Name),
		Description:           req.Description,
		Clusters:              clusters,
		ClusterMountEndpoints: maps.Clone(ptr.Deref(req.ClusterMountEndpoints, nil)),
	}
	for cluster := range stored.ClusterMountEndpoints {
		if !slices.Contains(clusters, cluster) {
			return StoredClass{}, fmt.Errorf("cluster_mount_endpoints names cluster %q, which is not one of the storage's clusters", cluster)
		}
	}
	switch storageType {
	case storageref.TypeHostPath:
		return normalizeHostPathStorage(req, stored)
	case storageref.TypeSMB:
		return normalizeSMBStorage(req, stored)
	}
	return normalizeS3Storage(req, stored)
}

// normalizeClusters is the sorted list of the clusters, each named once.
func normalizeClusters(requested []string) ([]string, error) {
	clusters := make([]string, 0, len(requested))
	for _, cluster := range requested {
		cluster = strings.TrimSpace(cluster)
		if cluster == "" {
			return nil, fmt.Errorf("cluster IDs must not be empty")
		}
		if problems := validation.IsDNS1123Label(cluster); len(problems) != 0 {
			return nil, fmt.Errorf("invalid cluster ID %q: %s", cluster, strings.Join(problems, "; "))
		}
		clusters = append(clusters, cluster)
	}
	if len(clusters) == 0 {
		return nil, fmt.Errorf("clusters is required")
	}
	slices.Sort(clusters)
	return slices.Compact(clusters), nil
}

// CopyCredentials uses the endpoint and credentials of an existing declaration.
func (req *ClassRequest) CopyCredentials(source StoredClass) {
	req.Provider, req.Endpoint, req.Region, req.PathStyle = source.Provider, source.Endpoint, source.Region, source.PathStyle
	req.AccessKeyId, req.AccessKeySecret = source.AccessKeyID, source.AccessKey
}

// ApplyUpdateDefaults preserves existing fields omitted from an update.
func (req *ClassRequest) ApplyUpdateDefaults(existing StoredClass) error {
	if existing.Type != NormalizeType(req.Type) {
		return fmt.Errorf("storage class type cannot be changed")
	}
	if req.ClusterMountEndpoints == nil {
		endpoints := maps.Clone(existing.ClusterMountEndpoints)
		// The endpoint of a cluster the update removes goes with it.
		maps.DeleteFunc(endpoints, func(cluster, _ string) bool { return !slices.Contains(req.Clusters, cluster) })
		req.ClusterMountEndpoints = &endpoints
	}
	switch existing.Type {
	case storageref.TypeSMB:
		if req.Password == "" {
			req.Password = existing.Password
		}
	case storageref.TypeHostPath:
		if req.Username == "" {
			req.Username = existing.Username
		}
		if req.Password == "" {
			req.Password = existing.Password
		}
	case storageref.TypeS3:
		if req.AccessKeyId == "" || isMaskedStorageAccessKeyID(req.AccessKeyId) {
			req.AccessKeyId = existing.AccessKeyID
		}
		if req.AccessKeySecret == "" {
			req.AccessKeySecret = existing.AccessKey
		}
		if req.MountOptions == nil {
			options := append([]string{}, existing.MountOptions...)
			req.MountOptions = &options
		}
		if req.VFSCacheMode == "" && (req.MountProfile == "" || req.MountProfile == existing.MountProfile) {
			req.VFSCacheMode = existing.VFSCacheMode
		}
		if req.MountProfile == "" {
			req.MountProfile = existing.MountProfile
		}
	}
	return nil
}
