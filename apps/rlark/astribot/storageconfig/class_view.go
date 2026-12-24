package storageconfig

import (
	"cmp"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
)

// ClassView is the public projection of a storage's mount settings and profiles.
type ClassView struct {
	Type                    string            `json:"type"`
	MountEndpoint           string            `json:"mount_endpoint,omitempty"`
	ClusterMountEndpoints   map[string]string `json:"cluster_mount_endpoints,omitempty"`
	Prefix                  string            `json:"prefix,omitempty"`
	VFSCacheMode            string            `json:"vfs_cache_mode,omitempty"`
	MountProfile            string            `json:"mount_profile,omitempty"`
	MountOptions            []string          `json:"mount_options"`
	EffectiveMountOptions   []string          `json:"effective_mount_options"`
	EffectiveBackendOptions map[string]string `json:"effective_backend_options,omitempty"`
	Host                    string            `json:"host,omitempty"`
	Share                   string            `json:"share,omitempty"`
	SubPath                 string            `json:"subPath,omitempty"`
	Username                string            `json:"username,omitempty"`
	Domain                  string            `json:"domain,omitempty"`
	Path                    string            `json:"path,omitempty"`
	FSType                  string            `json:"fs_type,omitempty"`
	// Profiles maps each mount profile a volume can choose to the
	// StorageClass it gets; the storage's own profile keeps storageClassName.
	Profiles       map[string]string `json:"profiles,omitempty"`
	DefaultProfile string            `json:"default_profile"`
}

func DescribeClass(id string, stored StoredClass) (ClassView, error) {
	view, err := View(id, stored)
	if err != nil {
		return ClassView{}, err
	}
	entry := ClassView{
		Type:                  stored.Type,
		MountEndpoint:         stored.MountEndpoint,
		ClusterMountEndpoints: stored.ClusterMountEndpoints,
		Prefix:                stored.Prefix,
		// Only an S3 storage chooses its cache mode; the others are listed with the usual one.
		VFSCacheMode:   cmp.Or(stored.VFSCacheMode, "writes"),
		MountProfile:   stored.MountProfile,
		Host:           stored.Host,
		Share:          stored.Share,
		SubPath:        stored.SubPath,
		Username:       stored.Username,
		Domain:         stored.Domain,
		Path:           stored.Path,
		FSType:         stored.FSType,
		Profiles:       view.StorageClasses,
		DefaultProfile: view.DefaultProfile,
	}
	if stored.Type != storageref.TypeS3 {
		return entry, nil
	}
	entry.MountOptions = append([]string{}, stored.MountOptions...)
	mount, err := ResolveS3MountOptions(stored.MountProfile, stored.VFSCacheMode, stored.MountOptions)
	if err != nil {
		return ClassView{}, err
	}
	entry.EffectiveMountOptions, entry.EffectiveBackendOptions = mount.Options, mount.Backend
	return entry, nil
}

const storageAccessKeyMask = "*****"

func MaskAccessKeyID(value string) string {
	if len(value) <= 4 {
		return storageAccessKeyMask
	}
	return value[:2] + storageAccessKeyMask + value[len(value)-2:]
}

func isMaskedStorageAccessKeyID(value string) bool {
	return strings.Contains(value, storageAccessKeyMask)
}
