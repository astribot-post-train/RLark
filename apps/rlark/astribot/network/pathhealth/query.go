package pathhealth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
)

// Query is which paths are shown, in which order and how many at once; an empty filter takes them all.
type Query struct {
	Transport, State, Source, Destination string
	Sort, Order                           string
	Limit                                 int
}

func (q Query) Validate() error {
	validTransport := slices.Contains([]string{"", string(observability.DirectTCP), string(observability.SSHRelay)}, q.Transport)
	validState := q.State == "" || slices.Contains(ProbeStates, q.State)
	validOrder := slices.Contains([]string{"asc", "desc"}, q.Order) &&
		slices.Contains([]string{"state", "upBps", "timeoutRate", "noReplyRate", "rttP95Ms", "updatedAt"}, q.Sort)
	if !validTransport || !validState || !validOrder || len(q.Source) > 64 || len(q.Destination) > 64 {
		return errors.New("invalid network path filters")
	}
	return nil
}

// Select is the paths of the query in its order, never nil: no paths are answered as an empty list.
func (q Query) Select(paths []Path) []Path {
	selected := []Path{}
	for _, path := range paths {
		if q.matches(path) {
			selected = append(selected, path)
		}
	}
	Sort(selected, q.Sort, q.Order == "desc")
	return selected
}

func (q Query) matches(path Path) bool {
	return (q.Transport == "" || q.Transport == string(path.Transport)) &&
		(q.State == "" || q.State == path.Health.ProbeState) &&
		(q.Source == "" || q.Source == path.Source.UID) &&
		(q.Destination == "" || q.Destination == path.Destination.UID)
}

// cursor is a place in what the query of the scope selects.
type cursor struct {
	Scope  string
	Offset int
}

// scope ties a cursor to its filters and sort, not to a snapshot: the console takes a new snapshot at every poll and
// stays on its page.
func (q Query) scope() string {
	encoded, _ := json.Marshal(q)
	sum := sha256.Sum256(encoded)
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// Cursor names the offset in what the query selects, and Offset reads it back.
func (q Query) Cursor(offset int) string {
	encoded, _ := json.Marshal(cursor{Scope: q.scope(), Offset: offset})
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func (q Query) Offset(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	var at cursor
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err == nil {
		err = json.Unmarshal(decoded, &at)
	}
	if err != nil || len(raw) > 128 || at.Scope != q.scope() || at.Offset <= 0 {
		return 0, errors.New("invalid network cursor")
	}
	return at.Offset, nil
}
