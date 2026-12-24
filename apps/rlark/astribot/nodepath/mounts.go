package nodepath

import (
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/moby/sys/mountinfo"
)

// Mount is one line of a mountinfo table.
type Mount struct {
	// Device is the file system's "major:minor": a bind of it has the same.
	Device     string
	MountPoint string
	FSType     string
}

// MountTable reads the mounts this process sees.
type MountTable func() ([]Mount, error)

// ReadMountInfo reads this process's mountinfo table.
func ReadMountInfo() ([]Mount, error) {
	table, err := mountinfo.GetMounts(nil)
	return mountsOf(table), err
}

func mountsOf(table []*mountinfo.Info) []Mount {
	mounts := make([]Mount, 0, len(table))
	for _, line := range table {
		device := fmt.Sprintf("%d:%d", line.Major, line.Minor)
		mounts = append(mounts, Mount{Device: device, MountPoint: line.Mountpoint, FSType: line.FSType})
	}
	return mounts
}

// covering is the mount the path lies on: the longest mount point that is
// the path or one of its parents. Later lines win a tie (a mount stacked on
// another at the same point hides it).
func covering(mounts []Mount, target string) (Mount, bool) {
	var best Mount
	found := false
	for _, mount := range mounts {
		point := mount.MountPoint
		if point != "/" && target != point && !strings.HasPrefix(target, point+"/") {
			continue
		}
		if !found || len(point) >= len(best.MountPoint) {
			best, found = mount, true
		}
	}
	return best, found
}

// CheckRoot finds the mount a storage's root lies on in the node's file
// systems (seen under hostRoot) and requires it to be one of its own, not the
// node's root file system (a directory that is only there because the file
// system did not mount would take the Pod's writes onto the node's system
// disk), and of fsType when given.
func CheckRoot(mounts []Mount, hostRoot, node, root, fsType string) (Mount, error) {
	target := path.Join(hostRoot, root)
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return Mount{}, fmt.Errorf("node %s has no directory %s", node, root)
	}
	mount, found := covering(mounts, target)
	nodeRoot := path.Clean(hostRoot)
	if !found || mount.MountPoint == nodeRoot || mount.MountPoint == "/" {
		expected := ""
		if fsType != "" {
			expected = ", expected " + fsType
		}
		return Mount{}, fmt.Errorf("node %s: %s is not on a mounted file system (it is on the node's root file system)%s",
			node, root, expected)
	}
	point := "/" + strings.TrimPrefix(strings.TrimPrefix(mount.MountPoint, nodeRoot), "/")
	if fsType != "" && mount.FSType != fsType {
		return Mount{}, fmt.Errorf("node %s: %s is mounted as %s, expected %s", node, point, mount.FSType, fsType)
	}
	return mount, nil
}
