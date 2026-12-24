package nodepath

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// Published is a target the node plugin bound, and what it bound.
type Published struct {
	Target       string `json:"target"`
	Root         string `json:"root"`
	FSType       string `json:"fsType,omitempty"`
	Device       string `json:"device"`
	PodNamespace string `json:"podNamespace,omitempty"`
	PodName      string `json:"podName,omitempty"`
	// Reported is set once the Pod was told its mount went stale.
	Reported bool `json:"reported,omitempty"`
}

// PublishedStore keeps the records in a directory that outlives the plugin
// (the plugin's directory on the node), one file per target.
type PublishedStore struct{ Dir string }

func (s *PublishedStore) file(target string) string {
	sum := sha256.Sum256([]byte(target))
	return filepath.Join(s.Dir, hex.EncodeToString(sum[:12])+".json")
}

func (s *PublishedStore) Put(record Published) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return nodefile.Replace(s.file(record.Target), bytes.NewReader(data), 0o600)
}

func (s *PublishedStore) Delete(target string) error {
	if err := os.Remove(s.file(target)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *PublishedStore) List() ([]Published, error) {
	paths, err := filepath.Glob(filepath.Join(s.Dir, "*.json"))
	if err != nil {
		return nil, err
	}
	records := make([]Published, 0, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var record Published
		if err := json.Unmarshal(data, &record); err != nil {
			return nil, fmt.Errorf("decode %s: %w", path, err)
		}
		records = append(records, record)
	}
	return records, nil
}
