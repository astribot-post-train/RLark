package addons

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

//go:embed catalog/*/bootstrap
var publishedFS embed.FS

// Published returns a file a built-in item publishes for machines that are
// not nodes yet (its bootstrap directory; a NodeClass's uplink.setup names
// one), named relative to the item, and whether the item is built in. What
// an item of the catalog directory publishes is read there by its reader.
func Published(item, name string) (data []byte, builtIn bool, err error) {
	if _, builtIn = Catalog.builtIn[item]; !builtIn {
		return nil, false, nil
	}
	if !fs.ValidPath(name) || !strings.HasPrefix(name, "bootstrap/") {
		return nil, true, fmt.Errorf("%s of %s is not a file the item publishes", name, item)
	}
	data, err = publishedFS.ReadFile(path.Join("catalog", item, name))
	return data, true, err
}
