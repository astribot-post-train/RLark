package storageconfig

// Host-path storage: a file system that nodes have already mounted at one
// directory (for example Kingsoft Cloud KPFS at /mnt/xc_kpfs/regular, of type
// kingstorage). RLark does not mount it: the node directory CSI driver
// (apps/rlark/astribot/nodepath) binds the directory into Pods, and its node plugin finds
// which nodes have it.

import (
	"fmt"
	"path"
	"regexp"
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
	return stored, nil
}
