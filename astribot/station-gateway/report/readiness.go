package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sha256hex"
)

const ReadinessPath = "/tmp/rlark-station-gateway-ready.json"
const readinessTTL = 30 * time.Second

type readiness struct {
	ConfigHash string    `json:"configHash"`
	CheckedAt  time.Time `json:"checkedAt"`
}

// WriteReady publishes only a completed successful reconciliation. The file is
// container-local and is replaced atomically so a concurrent probe cannot see
// a partial update.
func WriteReady(path string, data []byte, now time.Time) error {
	content, _ := json.Marshal(readiness{ConfigHash: sha256hex.Of(data), CheckedAt: now.UTC()})
	return nodefile.Replace(path, bytes.NewReader(content), 0600)
}

// CheckReady checks reconciliation freshness, not peer connectivity.
func CheckReady(data []byte, path string, now time.Time) error {
	state, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read readiness: %w", err)
	}
	var r readiness
	if err := json.Unmarshal(state, &r); err != nil {
		return fmt.Errorf("decode readiness: %w", err)
	}
	age := now.Sub(r.CheckedAt)
	if age < 0 || age > readinessTTL {
		return errors.New("reconciliation is stale")
	}
	if r.ConfigHash != sha256hex.Of(data) {
		return errors.New("configuration has changed since reconciliation")
	}
	return nil
}
