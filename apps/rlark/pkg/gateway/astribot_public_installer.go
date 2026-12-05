package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

// publicInstaller is the installer Station API serves as an object of a storage machines on the Internet reach
// (--installer-storage): <prefix>/<sha256>.tar, at a URL signed for ttl.
func (g *Gateway) publicInstaller(ctx context.Context, ttl time.Duration) (stationidentity.Installer, error) {
	name, prefix, _ := strings.Cut(g.config.InstallerStorage, ":")
	if name == "" {
		return stationidentity.Installer{}, errors.New("the Gateway has no --installer-storage")
	}
	digest, err := g.stationBootstrap.BundleDigest(ctx)
	if err != nil {
		return stationidentity.Installer{}, fmt.Errorf("read the installer's sha256 from Station API: %w", err)
	}
	client, err := g.getStorageClient(ctx, name)
	if err != nil {
		return stationidentity.Installer{}, fmt.Errorf("storage %s: %w", name, err)
	}
	key := strings.Trim(prefix, "/") + "/" + digest + ".tar"
	exists, err := client.IsObjectExist(key)
	if err != nil {
		return stationidentity.Installer{}, fmt.Errorf("look for the installer %s in storage %s: %w", key, name, err)
	}
	if !exists {
		return stationidentity.Installer{}, fmt.Errorf("storage %s has no installer %s: put the one Station API serves there", name, key)
	}
	url, err := client.GetObjectURL(key, int64(ttl/time.Second))
	return stationidentity.Installer{URL: url, SHA256: digest}, err
}
