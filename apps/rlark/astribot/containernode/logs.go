package containernode

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

// logLimit is the size at which a run's log is rotated. One older file is kept
// (<log>.1), so at least as much stays as the kubelet's five files of 10 MiB.
const logLimit = 50 << 20

// runLog is the log file of one run, written by both of its streams.
type runLog struct {
	path string
	mu   sync.Mutex
	file *os.File
	size int
}

func openLog(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o640)
}

func (l *runLog) write(record []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size >= logLimit {
		os.Rename(l.path, l.path+".1")
		if file, err := openLog(l.path); err == nil {
			l.file.Close()
			l.file, l.size = file, 0
		}
	}
	l.file.Write(record)
	l.size += len(record)
}

// removeOldLogs keeps in a container's log directory the logs of run and of
// the run before it, as the kubelet does.
func removeOldLogs(dir string, run int32) {
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		name, _, _ := strings.Cut(entry.Name(), ".")
		if n, err := strconv.Atoi(name); err == nil && n < int(run)-1 {
			os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

// copyLog writes the lines of one stream in the CRI log format the kubelet
// reads: "<time> <stream> F <line>", and a line longer than 16 KiB as "P"
// parts followed by its "F" end. Each record is one append write, so the two
// streams interleave by whole records.
func copyLog(stream *os.File, log *runLog, name string) {
	defer os.Remove(stream.Name())
	defer stream.Close()
	reader := bufio.NewReaderSize(stream, 16<<10)
	for {
		line, err := reader.ReadSlice('\n')
		tag := "P"
		if err != bufio.ErrBufferFull {
			tag, line = "F", bytes.TrimSuffix(line, []byte("\n"))
		}
		if len(line) > 0 || err == nil {
			log.write(fmt.Appendf(nil, "%s %s %s %s\n", time.Now().Format(time.RFC3339Nano), name, tag, line))
		}
		if err != nil && err != bufio.ErrBufferFull {
			return
		}
	}
}

// readLog writes a CRI log as the kubelet serves it: the content of each
// record, with its time first when asked. With opts.Follow it keeps reading
// while follow reports that the container may write more.
func readLog(path string, opts corev1.PodLogOptions, w io.Writer, follow func() bool) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	records := &logReader{path: path, file: file, reader: bufio.NewReader(file)}
	defer func() { records.file.Close() }() // not file: a rotation replaces it
	if opts.Follow {
		records.follow = follow
	}
	if opts.TailLines != nil {
		offset, err := tailOffset(file, *opts.TailLines)
		if err != nil {
			return err
		}
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			return err
		}
	}
	var since time.Time
	if opts.SinceTime != nil {
		since = opts.SinceTime.Time
	}
	if opts.SinceSeconds != nil {
		since = time.Now().Add(-time.Duration(*opts.SinceSeconds) * time.Second)
	}
	limit := ptr.Deref(opts.LimitBytes, math.MaxInt64)
	for {
		record, err := records.next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		text := recordText(record, since, opts.Timestamps)
		if len(text) == 0 {
			continue
		}
		n, err := w.Write(text[:min(int64(len(text)), limit)])
		if limit -= int64(n); err != nil || limit == 0 {
			return err
		}
	}
}

// recordText is what is served of one record: nothing of one before since, and
// a line end only after the last part of a line.
func recordText(record []byte, since time.Time, timestamps bool) []byte {
	fields := bytes.SplitN(bytes.TrimSuffix(record, []byte("\n")), []byte(" "), 4)
	if len(fields) < 4 {
		return nil
	}
	at, err := time.Parse(time.RFC3339Nano, string(fields[0]))
	if err != nil || at.Before(since) {
		return nil
	}
	text := fields[3]
	if string(fields[2]) == "F" {
		text = append(text, '\n')
	}
	if timestamps {
		text = slices.Concat(fields[0], []byte(" "), text)
	}
	return text
}

// logReader reads the records of a log that may still be written and rotated.
type logReader struct {
	path      string
	file      *os.File
	reader    *bufio.Reader
	partial   []byte      // the start of a record whose end is not written yet
	successor *os.File    // the new file, once the log was rotated
	follow    func() bool // whether the container may write more; nil reads to the end only
	ended     bool        // follow has reported the end
}

// next returns the next record with its line end, or io.EOF after the last.
func (r *logReader) next() ([]byte, error) {
	for {
		data, err := r.reader.ReadBytes('\n')
		r.partial = append(r.partial, data...)
		if err == nil {
			record := r.partial
			r.partial = nil
			return record, nil
		}
		if err != io.EOF || !r.more() {
			return nil, err
		}
	}
}

// more reports at the end of the file whether to read again: in the file a
// rotation put in its place, or here, once more after the container has ended,
// so that neither the old file's last lines nor the container's are lost.
func (r *logReader) more() bool {
	if r.follow == nil {
		return false
	}
	if r.successor != nil {
		r.file.Close()
		r.file, r.successor = r.successor, nil
		r.reader.Reset(r.file)
		return true
	}
	if r.successor = rotated(r.file, r.path); r.successor != nil {
		return true
	}
	if r.ended {
		return false
	}
	if r.ended = !r.follow(); !r.ended {
		time.Sleep(250 * time.Millisecond)
	}
	return true
}

// rotated opens the log at path when it is no longer file, else returns nil.
func rotated(file *os.File, path string) *os.File {
	current, err := os.Open(path)
	if err != nil {
		return nil
	}
	was, wasErr := file.Stat()
	is, isErr := current.Stat()
	if wasErr != nil || isErr != nil || os.SameFile(was, is) {
		current.Close()
		return nil
	}
	return current
}

// tailOffset is where the last lines of file start. It reads backwards from
// the end, so a short tail of a long log reads little. The log ends with a
// newline, which does not start a line: found begins at -1.
func tailOffset(file *os.File, lines int64) (int64, error) {
	size, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	found, buffer := int64(-1), make([]byte, 64<<10)
	for end := size; end > 0; {
		start := max(0, end-int64(len(buffer)))
		chunk := buffer[:end-start]
		if _, err := file.ReadAt(chunk, start); err != nil {
			return 0, err
		}
		for i := bytes.LastIndexByte(chunk, '\n'); i >= 0; i = bytes.LastIndexByte(chunk[:i], '\n') {
			if found++; found == lines {
				return start + int64(i) + 1, nil
			}
		}
		end = start
	}
	return 0, nil
}
