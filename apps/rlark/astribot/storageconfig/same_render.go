package storageconfig

import (
	"encoding/json"
	"regexp"
	"strings"

	v1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
)

// smbPasswordLine matches the obscured SMB password in a rendered rclone
// config. rclone obscures with a random IV, so the line differs on every render.
var smbPasswordLine = regexp.MustCompile(`(?m)^(\s*pass = ).*$`)

// sameRender reports whether two Replication declarations render the same,
// so that re-rendering one stored declaration does not count as a change.
// An undecodable current declaration compares as different so the caller
// rewrites it.
func sameRender(current, desired map[string][]byte) bool {
	currentKey, ok := renderKey(current)
	if !ok {
		return false
	}
	desiredKey, ok := renderKey(desired)
	return ok && currentKey == desiredKey
}

func renderKey(data map[string][]byte) (string, bool) {
	manifests, err := yaml.YAMLToJSON(data["manifests"])
	if err != nil {
		return "", false
	}
	var objects []json.RawMessage
	if err := json.Unmarshal(manifests, &objects); err != nil {
		return "", false
	}
	// The stored fields are compared by value, not by their order in the JSON. An endpoint declaration has none.
	var fields map[string]json.RawMessage
	if len(data["storageclass"]) != 0 {
		if err := json.Unmarshal(data["storageclass"], &fields); err != nil {
			return "", false
		}
	}
	stored, _ := json.Marshal(fields)
	parts := []string{string(stored), string(data["config"])}
	for _, object := range objects {
		var delivery v1.Secret
		if err := json.Unmarshal(object, &delivery); err == nil && delivery.Type == distribution.DeliverySecretType {
			parts = append(parts, string(delivery.Data["config"]), string(smbPasswordLine.ReplaceAll(delivery.Data["manifests"], []byte("${1}*"))))
			continue
		}
		parts = append(parts, string(object))
	}
	return strings.Join(parts, "\x00"), true
}
