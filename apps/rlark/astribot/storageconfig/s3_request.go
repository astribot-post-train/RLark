package storageconfig

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"k8s.io/utils/ptr"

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
	prefix, err := cleanPrefix(req.Prefix)
	if err != nil {
		return StoredClass{}, err
	}
	profile := cmp.Or(strings.TrimSpace(req.MountProfile), storageref.ProfileDefault)
	mountOptions := slices.Clone(ptr.Deref(req.MountOptions, nil))
	cacheMode, err := s3CacheMode(profile, strings.TrimSpace(req.VFSCacheMode), mountOptions)
	if err != nil {
		return StoredClass{}, err
	}
	for cluster, endpoint := range stored.ClusterMountEndpoints {
		normalized, err := storage.NormalizeEndpoint(provider.Value, endpoint, req.Region)
		if err != nil || strings.TrimSpace(endpoint) == "" {
			return StoredClass{}, fmt.Errorf("cluster_mount_endpoints[%s]: endpoint must be an http or https URL", cluster)
		}
		stored.ClusterMountEndpoints[cluster] = normalized
	}
	stored.Type = storageref.TypeS3
	stored.Provider = provider.Value
	stored.Endpoint = endpoint
	stored.Region = strings.TrimSpace(req.Region)
	stored.PathStyle = storage.EffectivePathStyle(provider.Value, req.PathStyle)
	stored.AccessKeyID = req.AccessKeyId
	stored.AccessKey = req.AccessKeySecret
	stored.Bucket = req.Bucket
	stored.Prefix = prefix
	stored.MountEndpoint = mountEndpoint
	stored.MountProfile = profile
	stored.MountOptions = mountOptions
	stored.VFSCacheMode = cacheMode
	return stored, nil
}

// cleanPrefix trims slashes and rejects a prefix that is not a plain object path.
func cleanPrefix(value string) (string, error) {
	prefix := strings.Trim(strings.TrimSpace(value), "/")
	if strings.Contains(prefix, "\\") || strings.Contains(prefix, "//") || strings.IndexFunc(prefix, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("prefix must be a slash-separated object path")
	}
	for _, segment := range strings.Split(prefix, "/") {
		if segment == "." || segment == ".." {
			return "", fmt.Errorf("prefix must not contain dot segments")
		}
	}
	return prefix, nil
}

// s3CacheMode is the VFS cache mode the profile resolves to. A volume may
// choose any profile, so the mount options must combine with each of them.
func s3CacheMode(profile, requested string, mountOptions []string) (string, error) {
	_, _, cacheMode, err := ResolveS3MountOptions(profile, requested, mountOptions)
	if err != nil {
		return "", err
	}
	for _, other := range storageref.Profiles(storageref.TypeS3) {
		if other == profile {
			continue
		}
		if _, _, _, err := ResolveS3MountOptions(other, "", mountOptions); err != nil {
			return "", fmt.Errorf("mount_options with profile %s: %w", other, err)
		}
	}
	return cacheMode, nil
}
