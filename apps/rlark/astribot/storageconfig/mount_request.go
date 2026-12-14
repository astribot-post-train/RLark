package storageconfig

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
	"github.com/rlinf/rlark/apps/rlark/pkg/gateway/storage"
)

// normalizeS3Storage normalizes an S3 storage: its provider and endpoint, and
// how it is mounted: endpoints, prefix, profile and mount options.
func normalizeS3Storage(req ClassRequest, stored StoredClass) (StoredClass, error) {
	// rclone only warns about an unknown provider and falls back to a generic
	// config, so a wrong value would surface as I/O errors after mounting. The
	// lookup also turns display names (such as "Aliyun OSS") into the canonical value.
	provider, ok := storage.LookupProvider(req.Provider)
	if !ok {
		return StoredClass{}, fmt.Errorf("unsupported provider %q", req.Provider)
	}
	// The endpoint names the server only: the AWS SDK and rclone add the
	// bucket by the virtual-hosted rules themselves.
	endpoint, err := storage.NormalizeEndpoint(provider.Value, req.Endpoint, req.Region)
	if err != nil {
		return StoredClass{}, err
	}
	mountEndpoint := strings.TrimSpace(req.MountEndpoint)
	if mountEndpoint != "" {
		if mountEndpoint, err = storage.NormalizeEndpoint(provider.Value, mountEndpoint, req.Region); err != nil {
			return StoredClass{}, fmt.Errorf("mount_endpoint: %w", err)
		}
	}
	prefix := strings.Trim(strings.TrimSpace(req.Prefix), "/")
	if strings.Contains(prefix, "\\") || strings.Contains(prefix, "//") || strings.IndexFunc(prefix, unicode.IsControl) >= 0 {
		return StoredClass{}, fmt.Errorf("prefix must be a slash-separated object path")
	}
	for _, segment := range strings.Split(prefix, "/") {
		if segment == "." || segment == ".." {
			return StoredClass{}, fmt.Errorf("prefix must not contain dot segments")
		}
	}
	profile := strings.TrimSpace(req.MountProfile)
	if profile == "" {
		profile = storageref.ProfileDefault
	}
	var overrides []string
	if req.MountOptions != nil {
		overrides = append([]string{}, (*req.MountOptions)...)
	}
	_, _, cacheMode, err := ResolveS3MountOptions(profile, strings.TrimSpace(req.VFSCacheMode), overrides)
	if err != nil {
		return StoredClass{}, err
	}
	// A volume may choose any profile, so the storage's mount options must
	// combine with each of them.
	for _, other := range storageref.Profiles(storageref.TypeS3) {
		if other == profile {
			continue
		}
		if _, _, _, err := ResolveS3MountOptions(other, "", overrides); err != nil {
			return StoredClass{}, fmt.Errorf("mount_options with profile %s: %w", other, err)
		}
	}
	var clusterEndpoints map[string]string
	if req.ClusterMountEndpoints != nil && len(*req.ClusterMountEndpoints) != 0 {
		clusterEndpoints = make(map[string]string, len(*req.ClusterMountEndpoints))
		for cluster, endpoint := range *req.ClusterMountEndpoints {
			if !slices.Contains(stored.Clusters, cluster) {
				return StoredClass{}, fmt.Errorf("cluster_mount_endpoints names cluster %q, which is not one of the storage's clusters", cluster)
			}
			normalized, err := storage.NormalizeEndpoint(provider.Value, strings.TrimSpace(endpoint), req.Region)
			if err != nil || strings.TrimSpace(endpoint) == "" {
				return StoredClass{}, fmt.Errorf("cluster_mount_endpoints[%s]: endpoint must be an http or https URL", cluster)
			}
			clusterEndpoints[cluster] = normalized
		}
	}
	stored.Type, stored.Provider, stored.Endpoint, stored.Region = storageref.TypeS3, provider.Value, endpoint, strings.TrimSpace(req.Region)
	stored.AccessKeyID, stored.AccessKey, stored.Bucket = req.AccessKeyId, req.AccessKeySecret, req.Bucket
	stored.PathStyle = storage.EffectivePathStyle(provider.Value, req.PathStyle)
	stored.MountEndpoint, stored.ClusterMountEndpoints = mountEndpoint, clusterEndpoints
	stored.Prefix, stored.VFSCacheMode, stored.MountProfile, stored.MountOptions = prefix, cacheMode, profile, overrides
	return stored, nil
}
