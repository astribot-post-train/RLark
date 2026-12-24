package storageconfig

import (
	"cmp"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
)

// ClassView is the public projection of a storage's mount settings and profiles.
type ClassView struct {
	Type string `json:"type"`
	MountSettings
	ClusterMountEndpoints   map[string]string `json:"cluster_mount_endpoints,omitempty"`
	MountOptions            []string          `json:"mount_options"`
	EffectiveMountOptions   []string          `json:"effective_mount_options"`
	EffectiveBackendOptions map[string]string `json:"effective_backend_options,omitempty"`
	SubPath                 string            `json:"subPath,omitempty"`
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
		MountSettings:         stored.MountSettings,
		ClusterMountEndpoints: stored.ClusterMountEndpoints,
		SubPath:               stored.SubPath,
		Profiles:              view.StorageClasses,
		DefaultProfile:        view.DefaultProfile,
	}
	// Only an S3 storage chooses its cache mode; the others are listed with the usual one.
	entry.VFSCacheMode = cmp.Or(stored.VFSCacheMode, "writes")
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
