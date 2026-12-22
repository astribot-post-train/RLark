package containernode

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// markerVariable is set in every process of a container to "<pod uid>/<container>".
// Without PID namespaces or cgroups it is how the node finds a container's
// processes, also those that left its process group or outlived the agent.
const markerVariable = "RLARK_CONTAINER_NODE_ID"

// containerSpec is one container as the runtime starts it.
type containerSpec struct {
	Marker     string // "<pod uid>/<container>"
	Root       string
	Argv       []string
	Env        []string
	WorkingDir string
	UID, GID   uint32
	Binds      [][2]string // {host, inside}
	Log        string      // CRI log file
}

// argv is the proot command line that runs s.Argv in s.Root. /proc/1/fd/1 and
// /proc/1/fd/2 are the container's output FIFOs: scripts that write to the
// container log through PID 1's descriptors (">> /proc/1/fd/1") reach it here,
// where PID 1 is the machine's init.
func argv(cfg Config, s containerSpec) []string {
	args := []string{cfg.Proot, "-r", s.Root, "-w", cmp.Or(s.WorkingDir, "/"), "-b", "/proc", "-b", "/sys"}
	for _, bind := range s.Binds {
		args = append(args, "-b", bind[0]+":"+bind[1])
	}
	args = append(args, "-b", s.Log+".stdout:/proc/1/fd/1", "-b", s.Log+".stderr:/proc/1/fd/2")
	return append(args, s.Argv...)
}

// mountPoints makes in s.Root what each bind is mounted on, as runc does before
// mounting: proot binds nothing onto a path the root lacks. /dev, /proc and /sys
// are the machine's own binds, under which proot finds the bound paths.
func mountPoints(s containerSpec) error {
	for _, bind := range s.Binds {
		if top, _, _ := strings.Cut(strings.TrimPrefix(filepath.Clean(bind[1]), "/"), "/"); top == "" || top == "dev" || top == "proc" || top == "sys" {
			continue
		}
		point, err := inRoot(s.Root, bind[1])
		if err != nil {
			return err
		}
		if _, err := os.Lstat(point); err == nil {
			continue
		}
		info, err := os.Stat(bind[0])
		if err != nil {
			return err
		}
		if info.IsDir() {
			err = os.MkdirAll(point, 0o755)
		} else if err = os.MkdirAll(filepath.Dir(point), 0o755); err == nil {
			err = os.WriteFile(point, nil, 0o644)
		}
		if err != nil {
			return fmt.Errorf("mount point %s: %w", bind[1], err)
		}
	}
	return nil
}

// inRoot is path in root with the image's symlinks followed as the container
// sees them (an absolute target starts again at root), as runc resolves a mount
// point: /var/run -> /run is the root's /run, and no link leads out of root.
func inRoot(root, path string) (string, error) {
	resolved, rest := "", strings.Split(path, "/")
	for hops := 0; len(rest) > 0; {
		part := rest[0]
		rest = rest[1:]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			resolved = strings.TrimSuffix(filepath.Dir(resolved), ".")
			continue
		}
		next := filepath.Join(resolved, part)
		target, err := os.Readlink(filepath.Join(root, next))
		if err != nil { // not a link, or not there yet
			resolved = next
			continue
		}
		if hops++; hops > 40 {
			return "", fmt.Errorf("%s: too many links in %s", path, root)
		}
		if filepath.IsAbs(target) {
			resolved = ""
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return filepath.Join(root, resolved), nil
}

// command runs args inside the root of s: the container itself, its probes,
// preStop hooks and exec sessions. The caller sets the command's I/O.
func command(cfg Config, s containerSpec, args []string) *exec.Cmd {
	s.Argv = args
	line := argv(cfg, s)
	cmd := exec.Command(line[0], line[1:]...)
	cmd.Env = append(slices.Clip(s.Env), markerVariable+"="+s.Marker)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if s.UID != uint32(os.Getuid()) || s.GID != uint32(os.Getgid()) {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: s.UID, Gid: s.GID}
	}
	return cmd
}

// start starts the container. Its stdout and stderr are named FIFOs (bound
// at /proc/1/fd/1 and 2) that the agent copies into the CRI log until every
// writer is gone, as a container runtime's shim does with its pipes; the
// returned command ends when the container's main process does, with its exit
// status: --kill-on-exit has proot end what that process leaves behind, which
// it would otherwise wait for and whose status it would return.
func start(cfg Config, s containerSpec) (*exec.Cmd, error) {
	if err := os.MkdirAll(filepath.Dir(s.Log), 0o755); err != nil {
		return nil, err
	}
	cmd := command(cfg, s, s.Argv)
	cmd.Args = slices.Insert(cmd.Args, 1, "--kill-on-exit")
	var files []*os.File // the log, then per stream: FIFO read end, FIFO write end
	closeAll := func() {
		for _, f := range files {
			f.Close()
		}
	}
	file, err := openLog(s.Log)
	if err != nil {
		return nil, err
	}
	files = append(files, file)
	for _, stream := range []string{"stdout", "stderr"} {
		fifo := s.Log + "." + stream
		os.Remove(fifo)
		if err := errors.Join(syscall.Mkfifo(fifo, 0o600), os.Chown(fifo, int(s.UID), int(s.GID))); err != nil {
			closeAll()
			return nil, err
		}
		// Non-blocking, so opening the read end does not wait for a writer.
		reader, readerErr := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		writer, writerErr := os.OpenFile(fifo, os.O_WRONLY, 0)
		files = append(files, reader, writer)
		if err := errors.Join(readerErr, writerErr); err != nil {
			closeAll()
			return nil, err
		}
	}
	cmd.Stdout, cmd.Stderr = files[2], files[4]
	if err := cmd.Start(); err != nil {
		closeAll()
		return nil, err
	}
	files[2].Close()
	files[4].Close()
	log := &runLog{path: s.Log, file: file}
	var streams sync.WaitGroup
	streams.Go(func() { copyLog(files[1], log, "stdout") })
	streams.Go(func() { copyLog(files[3], log, "stderr") })
	go func() {
		streams.Wait()
		log.file.Close()
	}()
	return cmd, nil
}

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

// prootRoot is the root a container's proot is started on, which names its
// container: <work>/pods/<pod uid>/containers/<name>/rootfs.
var prootRoot = regexp.MustCompile(`/pods/([^/]+)/containers/([^/]+)/rootfs$`)

// processes lists the processes whose marker satisfies match. A process's
// marker is in its environment; the environment of a container that runs as
// another user cannot be read without CAP_SYS_PTRACE, so a container's proot
// is also known by the root on its command line, and every process it traces
// by its TracerPid: both are readable by anyone. Zombies are not listed.
func processes(match func(marker string) bool) []int {
	entries, _ := os.ReadDir("/proc")
	markers, tracers := map[int]string{}, map[int]int{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		environ, _ := os.ReadFile(filepath.Join(dir, "environ"))
		for variable := range strings.SplitSeq(string(environ), "\x00") {
			if marker, ok := strings.CutPrefix(variable, markerVariable+"="); ok {
				markers[pid] = marker
			}
		}
		cmdline, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
		args := strings.Split(string(cmdline), "\x00")
		if i := slices.Index(args, "-r"); i > 0 && i+1 < len(args) && filepath.Base(args[0]) == "proot" {
			if m := prootRoot.FindStringSubmatch(args[i+1]); m != nil {
				markers[pid] = m[1] + "/" + m[2]
			}
		}
		status, _ := os.ReadFile(filepath.Join(dir, "status"))
		for line := range strings.SplitSeq(string(status), "\n") {
			if value, ok := strings.CutPrefix(line, "TracerPid:"); ok {
				tracers[pid], _ = strconv.Atoi(strings.TrimSpace(value))
			}
		}
	}
	var pids []int
	for pid, tracer := range tracers {
		marker, ok := markers[pid]
		if !ok {
			marker, ok = markers[tracer]
		}
		if ok && match(marker) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// stop ends a container the way a runtime does: SIGTERM to its main process,
// the one its proot started, and once that has exited or grace is over SIGKILL
// to everything of the container that is left, exec sessions included.
func stop(marker string, proot int, exited <-chan struct{}, grace time.Duration) {
	ours := func(m string) bool { return m == marker }
	groups := processGroups(ours)
	children, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", proot, proot))
	for _, child := range strings.Fields(string(children)) {
		pid, _ := strconv.Atoi(child)
		syscall.Kill(pid, syscall.SIGTERM)
	}
	select {
	case <-exited:
	case <-time.After(grace):
	}
	maps.Copy(groups, processGroups(ours))
	killGroups(groups)
}

// killLeftovers kills the containers of an earlier agent on this machine: the
// agent does not know their state, so their pods start them again. It waits
// until they are gone, so their GPUs are free, or until ctx ends: a process
// stuck in the kernel (a hung GPU driver or mount) outlives SIGKILL.
func killLeftovers(ctx context.Context) {
	all := func(string) bool { return true }
	logged := time.Now()
	for pids := processes(all); len(pids) > 0 && ctx.Err() == nil; pids = processes(all) {
		killGroups(processGroups(all))
		if time.Since(logged) > 5*time.Second {
			slog.Warn("processes of an earlier run do not end; the node waits for them", "pids", pids)
			logged = time.Now()
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// processGroups are the process groups of every process match marks, through
// which children that dropped their environment are also reached.
func processGroups(match func(marker string) bool) map[int]bool {
	groups := map[int]bool{}
	for _, pid := range processes(match) {
		if group, err := syscall.Getpgid(pid); err == nil {
			groups[group] = true
		}
	}
	return groups
}

func killGroups(groups map[int]bool) {
	for group := range groups {
		syscall.Kill(-group, syscall.SIGKILL)
	}
}

// readLog writes a CRI log as the kubelet serves it: the content of each
// record, with its time first when asked. With opts.Follow it keeps reading
// while follow reports that the container may write more, then reads once
// more so the last lines are not lost, and goes on in the new file when the
// log is rotated.
func readLog(path string, opts corev1.PodLogOptions, w io.Writer, follow func() bool) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { file.Close() }()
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
	limit := int64(math.MaxInt64)
	if opts.LimitBytes != nil {
		limit = *opts.LimitBytes
	}
	reader := bufio.NewReader(file)
	var pending []byte
	var next *os.File // the new file, once the log was rotated; file is read to its end first
	last := false
	for {
		data, err := reader.ReadBytes('\n')
		pending = append(pending, data...)
		if err == io.EOF {
			if !opts.Follow {
				return nil
			}
			if next != nil {
				file.Close()
				file, next = next, nil
				reader.Reset(file)
				continue
			}
			if next = rotated(file, path); next != nil {
				continue
			}
			if last {
				return nil
			}
			if last = !follow(); !last {
				time.Sleep(250 * time.Millisecond)
			}
			continue
		}
		if err != nil {
			return err
		}
		fields := bytes.SplitN(bytes.TrimSuffix(pending, []byte("\n")), []byte(" "), 4)
		pending = nil
		if len(fields) < 4 {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, string(fields[0]))
		if err != nil || at.Before(since) {
			continue
		}
		out := fields[3]
		if string(fields[2]) == "F" {
			out = append(out, '\n')
		}
		if opts.Timestamps {
			out = slices.Concat(fields[0], []byte(" "), out)
		}
		n, err := w.Write(out[:min(int64(len(out)), limit)])
		if limit -= int64(n); err != nil || limit == 0 {
			return err
		}
	}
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
