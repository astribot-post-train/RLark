package release

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// recordBefore writes the state before the run, which a run back is taken to, and opens the run's log beside it.
func (r *Run) recordBefore(current State) (string, *os.File, error) {
	stamp := time.Now().UTC().Format("20060102-150405.000")
	if err := os.MkdirAll(r.Site.Environment.State, 0o700); err != nil {
		return "", nil, err
	}
	before := filepath.Join(r.Site.Environment.State, stamp+"-before.json")
	data, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(before, data, 0o600); err != nil {
		return "", nil, err
	}
	record, err := os.Create(filepath.Join(r.Site.Environment.State, stamp+"-"+r.Name+".log"))
	if err != nil {
		return "", nil, err
	}
	r.log.record = bufio.NewWriter(record)
	r.log.printf("the state before is recorded in %s", before)
	return before, record, nil
}

// logTo writes every line to out with the time of day, and to the record.
type logTo struct {
	out    io.Writer
	record *bufio.Writer
}

func (l logTo) printf(format string, args ...any) {
	line := time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, args...) + "\n"
	_, _ = io.WriteString(l.out, line)
	if l.record != nil {
		_, _ = l.record.WriteString(line)
		_ = l.record.Flush()
	}
}
