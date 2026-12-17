package storageconfig

// Host-path storage: a file system that nodes have already mounted at one
// directory (for example Kingsoft Cloud KPFS at /mnt/xc_kpfs/regular, of type
// kingstorage). RLark does not mount it: the node directory CSI driver
// (apps/rlark/astribot/nodepath) binds the directory into Pods, and its node plugin finds
// which nodes have it. A cluster whose nodes do not have the directory reaches
// it through a relay (cluster_mount_endpoints: cluster -> smb://host/share):
// the storage-relay Addon shares the directory over SMB from a node that has
// it, and that cluster's Pods mount the share with rclone, at the same place.

import (
	"fmt"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
)

var fsTypePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

func normalizeHostPathStorage(req ClassRequest, stored StoredClass) (StoredClass, error) {
	directory := strings.TrimSpace(req.Path)
	if !path.IsAbs(directory) || path.Clean(directory) != directory || directory == "/" || strings.IndexFunc(directory, unicode.IsControl) >= 0 {
		return StoredClass{}, fmt.Errorf("path must be a clean absolute directory other than /")
	}
	fsType := strings.TrimSpace(req.FSType)
	if fsType != "" && !fsTypePattern.MatchString(fsType) {
		return StoredClass{}, fmt.Errorf("fs_type must be a file system type as /proc/mounts lists it, such as kingstorage")
	}
	stored.Type, stored.Path, stored.FSType = storageref.TypeHostPath, directory, fsType
	if req.ClusterMountEndpoints == nil || len(*req.ClusterMountEndpoints) == 0 {
		return stored, nil
	}
	for cluster, endpoint := range *req.ClusterMountEndpoints {
		if !slices.Contains(stored.Clusters, cluster) {
			return StoredClass{}, fmt.Errorf("cluster_mount_endpoints names cluster %q, which is not one of the storage's clusters", cluster)
		}
		if _, _, err := relayShare(endpoint); err != nil {
			return StoredClass{}, fmt.Errorf("cluster_mount_endpoints[%s]: %w", cluster, err)
		}
	}
	if strings.TrimSpace(req.Username) == "" || req.Password == "" {
		return StoredClass{}, fmt.Errorf("a relayed host-path storage needs the relay share's username and password")
	}
	stored.ClusterMountEndpoints = maps.Clone(*req.ClusterMountEndpoints)
	stored.Username, stored.Password = strings.TrimSpace(req.Username), req.Password
	return stored, nil
}

// relayShare reads a relay endpoint, smb://host/share.
func relayShare(endpoint string) (host, share string, err error) {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Scheme != "smb" || !smbHostPattern.MatchString(parsed.Host) {
		return "", "", fmt.Errorf("a relay is smb://host/share, not %q", endpoint)
	}
	share, err = cleanSMBPath("share", parsed.Path, false)
	if err != nil || share == "" {
		return "", "", fmt.Errorf("a relay is smb://host/share, not %q", endpoint)
	}
	return parsed.Host, share, nil
}

// relayMountOptions read a relay, often across a WAN link, in parallel chunks:
// one SMB read costs a round trip, so a single stream caps a 40 ms link at about
// 25 MB/s, and a Pod's cold start reads gigabytes of weights.
var relayMountOptions = []string{"vfs-read-chunk-streams=16", "vfs-read-chunk-size=8M"}

// relayed is a host-path storage as a cluster reaching it through the relay
// at endpoint mounts it: the relay's SMB share.
func relayed(stored StoredClass, endpoint string) StoredClass {
	stored.Type, stored.Path, stored.FSType, stored.MountOptions = storageref.TypeSMB, "", "", relayMountOptions
	stored.Host, stored.Share, _ = relayShare(endpoint)
	return stored
}
