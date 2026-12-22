package storageconfig

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
	"github.com/rlinf/rlark/apps/rlark/pkg/gateway/storage"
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

// EffectiveVFSCacheMode is the cache mode of a record stored before
// vfs_cache_mode was recorded: rclone's writes.
func EffectiveVFSCacheMode(mode string) string {
	if mode == "" {
		return "writes"
	}
	return mode
}

func CredentialErrorMessage(err error, port string) string {
	if strings.Contains(err.Error(), "connect smb server") {
		return "smb server is not reachable on port " + port
	}
	return "storage credentials cannot access the configured bucket"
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

// rejectForeignFields refuses a request that sets a field its storage type
// does not take.
func rejectForeignFields(req ClassRequest, storageType string) error {
	filled := func(value string) bool { return strings.TrimSpace(value) != "" }
	if storageType != storageref.TypeHostPath && (filled(req.Path) || filled(req.FSType)) {
		return errors.New("path and fs_type are only supported for host-path storage")
	}
	if storageType == storageref.TypeSMB && req.ClusterMountEndpoints != nil && len(*req.ClusterMountEndpoints) != 0 {
		return errors.New("cluster_mount_endpoints is only supported for S3 and host-path storage")
	}
	switch storageType {
	case storageref.TypeSMB:
		if filled(req.MountEndpoint) {
			return errors.New("mount_endpoint is only supported for S3 storage")
		}
		// Any mount_profile or mount_options, even an empty list, is refused:
		// an SMB storage keeps none of them.
		if filled(req.Prefix) || filled(req.VFSCacheMode) || req.MountProfile != "" || req.MountOptions != nil {
			return errors.New("prefix and vfs_cache_mode are only supported for S3 storage")
		}
	case storageref.TypeHostPath:
		fields := []struct {
			name   string
			filled bool
		}{
			{"provider", filled(req.Provider)}, {"endpoint", filled(req.Endpoint)}, {"mount_endpoint", filled(req.MountEndpoint)},
			{"bucket", filled(req.Bucket)}, {"prefix", filled(req.Prefix)}, {"vfs_cache_mode", filled(req.VFSCacheMode)},
			{"mount_profile", filled(req.MountProfile)}, {"mount_options", req.MountOptions != nil && len(*req.MountOptions) != 0},
			{"access_key_id", filled(req.AccessKeyId)}, {"access_key_secret", filled(req.AccessKeySecret)},
			{"host", filled(req.Host)}, {"share", filled(req.Share)}, {"sub_path", filled(req.SubPath)},
			{"domain", filled(req.Domain)}, {"credentials_from", filled(req.CredentialsFrom)},
		}
		for _, field := range fields {
			if field.filled {
				return fmt.Errorf("%s is not supported for host-path storage", field.name)
			}
		}
	}
	return nil
}

func NormalizeClass(req ClassRequest) (StoredClass, error) {
	storageType := NormalizeType(req.Type)
	if storageType != storageref.TypeS3 && storageType != storageref.TypeSMB && storageType != storageref.TypeHostPath {
		return StoredClass{}, fmt.Errorf("unsupported storage type %q", req.Type)
	}
	if fields := requiredStorageClassFields(req, storageType); len(fields) != 0 {
		return StoredClass{}, &RequiredFieldsError{Fields: fields}
	}
	clusters := make([]string, 0, len(req.Clusters))
	for _, cluster := range req.Clusters {
		cluster = strings.TrimSpace(cluster)
		if cluster == "" {
			return StoredClass{}, fmt.Errorf("cluster IDs must not be empty")
		}
		if problems := validation.IsDNS1123Label(cluster); len(problems) != 0 {
			return StoredClass{}, fmt.Errorf("invalid cluster ID %q: %s", cluster, strings.Join(problems, "; "))
		}
		clusters = append(clusters, cluster)
	}
	if len(clusters) == 0 {
		return StoredClass{}, fmt.Errorf("clusters is required")
	}
	sort.Strings(clusters)
	if err := rejectForeignFields(req, storageType); err != nil {
		return StoredClass{}, err
	}
	stored := StoredClass{Version: DeclarationVersion, Name: strings.TrimSpace(req.Name), Description: req.Description, Clusters: slices.Compact(clusters)}
	switch storageType {
	case storageref.TypeHostPath:
		return normalizeHostPathStorage(req, stored)
	case storageref.TypeSMB:
		return normalizeSMBStorage(req, stored)
	}
	return normalizeS3Storage(req, stored)
}

func ValidateClassCredentials(ctx context.Context, stored StoredClass) error {
	switch stored.Type {
	case storageref.TypeSMB:
		return validateSMBReachable(ctx, stored.Host, SMBPort)
	case storageref.TypeHostPath:
		// The directory lives on the nodes; a Pod that cannot mount it reports
		// FailedMount on its node.
		return nil
	}
	config := storage.DefaultConfig()
	config.Provider = stored.Provider
	config.Endpoint = stored.Endpoint
	config.AccessKeyId = stored.AccessKeyID
	config.SecretAccessKey = stored.AccessKey
	config.Region = stored.Region
	config.UsePathStyle = stored.PathStyle
	config.Bucket = stored.Bucket
	client, err := storage.NewClient(config)
	if err != nil {
		return fmt.Errorf("create storage client: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := client.ValidateBucketCredentials(ctx); err != nil {
		return fmt.Errorf("head storage bucket: %w", err)
	}
	return nil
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
		if req.ClusterMountEndpoints == nil {
			endpoints := maps.Clone(existing.ClusterMountEndpoints)
			// The relay of a cluster the update removes goes with it.
			maps.DeleteFunc(endpoints, func(cluster, _ string) bool { return !slices.Contains(req.Clusters, cluster) })
			req.ClusterMountEndpoints = &endpoints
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
			req.VFSCacheMode = EffectiveVFSCacheMode(existing.VFSCacheMode)
		}
		if req.MountProfile == "" {
			req.MountProfile = existing.MountProfile
		}
		if req.ClusterMountEndpoints == nil {
			endpoints := maps.Clone(existing.ClusterMountEndpoints)
			req.ClusterMountEndpoints = &endpoints
		}
	}
	return nil
}

const SMBPort = "445"
