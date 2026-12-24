package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The release's record in kcp (rlarkctl release apply writes it after every release it brings the site to): the
// images and the Addon versions a new cluster is made with, and the files of the release's tree it applies to a
// member cluster. A new cluster is made at the release the site is at, never as some other cluster is.
const (
	releaseFileMemberRBAC        = "member-rbac.yaml"
	releaseFileOperationRBAC     = "node-operation-member-rbac.yaml"
	releaseFileStationAgent      = "station-agent.yaml"
	releaseFileReleaseMemberRBAC = "release-member-rbac.yaml"
)

type provisionRelease struct {
	Name string
	// Registry is RegistryHost:RegistryPort.
	Registry, RegistryHost, RegistryPort string
	Images                               map[string]string
	Addons                               map[string]release.AddonState
	Files                                map[string]string
}

// currentRelease reads the record, and refuses one that lacks what a new cluster is made with.
func (g *Service) currentRelease(ctx context.Context) (provisionRelease, error) {
	record, err := g.rawClient.CoreV1().ConfigMaps(release.RecordNamespace).Get(ctx, release.RecordName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return provisionRelease{}, fmt.Errorf("there is no release record (%s/%s): "+
			"a cluster is made at the release the site is at, which the release command records",
			release.RecordNamespace, release.RecordName)
	}
	if err != nil {
		return provisionRelease{}, fmt.Errorf("read the release record: %w", err)
	}
	current := provisionRelease{Name: record.Data["release"], Registry: record.Data["registry"], Files: map[string]string{}}
	for file, into := range map[string]any{"images.json": &current.Images, "addons.json": &current.Addons} {
		if err := json.Unmarshal([]byte(record.Data[file]), into); err != nil {
			return provisionRelease{}, fmt.Errorf("the release record's %s: %w", file, err)
		}
	}
	var missing []string
	for _, image := range []string{"cluster-agent", "tools", "node-agent", "station-agent", "station-wireguard", "cluster-check"} {
		if current.Images[image] == "" {
			missing = append(missing, "image "+image)
		}
	}
	for _, file := range []string{releaseFileMemberRBAC, releaseFileOperationRBAC, releaseFileStationAgent, releaseFileReleaseMemberRBAC} {
		if current.Files[file] = record.Data[file]; current.Files[file] == "" {
			missing = append(missing, file)
		}
	}
	if len(missing) > 0 {
		return provisionRelease{}, fmt.Errorf("the release record %s has no %s", current.Name, strings.Join(missing, ", "))
	}
	if current.RegistryHost, current.RegistryPort, err = net.SplitHostPort(current.Registry); err != nil {
		return provisionRelease{}, fmt.Errorf("the release's registry %q is not host:port", current.Registry)
	}
	return current, nil
}
