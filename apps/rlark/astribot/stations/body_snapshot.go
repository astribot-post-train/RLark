package stations

import (
	"encoding/json"
	"io"
)

const (
	BodySnapshotPath  = "/body-state"
	bodySnapshotLimit = 32 << 10
)

// ReadBodySnapshot reads what the robot Addon answers at BodySnapshotPath; ok when it is a readable snapshot of that
// Node instance.
func ReadBodySnapshot(answer io.Reader, nodeUID string) (snapshot json.RawMessage, ok bool) {
	var source struct {
		Version int    `json:"version"`
		NodeUID string `json:"nodeUID"`
	}
	snapshot, err := io.ReadAll(io.LimitReader(answer, bodySnapshotLimit))
	readable := err == nil && json.Unmarshal(snapshot, &source) == nil && source.Version == 1
	return snapshot, readable && source.NodeUID == nodeUID
}
