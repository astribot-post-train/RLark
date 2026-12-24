package storageconfig

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
)

var s3MountOptions = slices.Concat(vfsMountOptions, []string{"transfers=8", "checkers=16", "fast-list"})

// S3Mount is how a profile of an S3 storage is mounted.
type S3Mount struct {
	// Options are the mount's rclone VFS flags, sorted.
	Options []string
	// Backend options are rendered into the remote config, not passed as VFS flags.
	Backend   map[string]string
	CacheMode string
}

// ResolveS3MountOptions validates and resolves an operator's mount policy.
func ResolveS3MountOptions(profile, cacheMode string, overrides []string) (S3Mount, error) {
	options, backend, err := s3ProfileOptions(profile, cacheMode)
	if err != nil {
		return S3Mount{}, err
	}
	seen := make(map[string]bool)
	for _, raw := range overrides {
		key, value := cutMountOption(raw)
		if seen[key] {
			return S3Mount{}, fmt.Errorf("duplicate mount option %q", key)
		}
		seen[key] = true
		if err := validateS3MountOption(key, value); err != nil {
			return S3Mount{}, err
		}
		if backendKey, ok := strings.CutPrefix(key, "s3-"); ok {
			backend[strings.ReplaceAll(backendKey, "-", "_")] = value
		} else {
			options[key] = value
		}
	}
	if profile == storageref.ProfileArchive && options["vfs-cache-mode"] != "off" {
		return S3Mount{}, fmt.Errorf("archive profile requires vfs-cache-mode=off")
	}
	if profile == storageref.ProfileRead && options["read-only"] != "true" {
		return S3Mount{}, fmt.Errorf("read profile requires read-only=true")
	}
	if cacheMode != "" && options["vfs-cache-mode"] != cacheMode {
		return S3Mount{}, fmt.Errorf("vfs_cache_mode conflicts with mount profile/options")
	}
	result := make([]string, 0, len(options))
	for _, key := range slices.Sorted(maps.Keys(options)) {
		result = append(result, key+"="+options[key])
	}
	return S3Mount{Options: result, Backend: backend, CacheMode: options["vfs-cache-mode"]}, nil
}

// s3ProfileOptions are the mount and backend options a profile starts from,
// before a storage's own mount options.
func s3ProfileOptions(profile, cacheMode string) (options, backend map[string]string, err error) {
	options, backend = make(map[string]string), make(map[string]string)
	for _, option := range s3MountOptions {
		key, value := cutMountOption(option)
		options[key] = value
	}
	if cacheMode == "off" {
		options["vfs-cache-mode"] = "off"
	}
	switch profile {
	case storageref.ProfileDefault:
	case storageref.ProfileRead:
		options["read-only"] = "true"
	case storageref.ProfileArchive:
		options["vfs-cache-mode"] = "off"
		options["dir-cache-time"] = "5s"
		options["attr-timeout"] = "1s"
		backend["chunk_size"] = "32Mi"
		backend["upload_concurrency"] = "4"
	default:
		return nil, nil, fmt.Errorf("mount_profile must be default, read or archive")
	}
	return options, backend, nil
}

// cutMountOption splits key=value; an option without a value is a flag that is on.
func cutMountOption(option string) (key, value string) {
	key, value, hasValue := strings.Cut(option, "=")
	if !hasValue {
		value = "true"
	}
	return key, value
}

func validateS3MountOption(key, value string) error {
	bad := func() error { return fmt.Errorf("invalid or unsupported mount option %q", key) }
	if strings.ContainsAny(value, "\r\n\x00") {
		return bad()
	}
	switch key {
	case "vfs-cache-mode":
		if value != "writes" && value != "off" {
			return bad()
		}
	case "read-only", "fast-list":
		if value != "true" && value != "false" {
			return bad()
		}
	case "dir-cache-time", "attr-timeout", "poll-interval", "vfs-write-back", "vfs-cache-max-age":
		d, err := time.ParseDuration(value)
		if err != nil || d < 0 {
			return bad()
		}
	case "transfers", "checkers", "low-level-retries", "s3-upload-concurrency":
		n, err := strconv.ParseInt(value, 10, 32)
		if err != nil || n < 1 {
			return bad()
		}
	case "buffer-size", "s3-chunk-size":
		q, err := resource.ParseQuantity(value)
		if err != nil || q.Sign() < 0 || q.AsApproximateFloat64() != float64(q.Value()) {
			return bad()
		}
		if key == "s3-chunk-size" && (q.Value() < 5*1024*1024 || q.Value() > 5_000_000_000) {
			return bad()
		}
	default:
		// In particular, ignore-checksum, credentials, arbitrary paths and
		// remote-control flags cannot be injected through a mount declaration.
		// tpslimit is not a mount option either: the node plugin has one
		// transaction limiter per process (csi-driver-rclone Addon, nodeTpsLimit).
		return bad()
	}
	return nil
}
