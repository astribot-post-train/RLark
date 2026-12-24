package containernode

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
)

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
// mounting: proot binds nothing onto a path the root lacks.
func mountPoints(s containerSpec) error {
	for _, bind := range s.Binds {
		// /dev, /proc and /sys are the machine's own binds, under which proot finds the bound paths.
		top, _, _ := strings.Cut(strings.TrimPrefix(filepath.Clean(bind[1]), "/"), "/")
		if slices.Contains([]string{"", "dev", "proc", "sys"}, top) {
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

// killOnExit has proot end what the command's main process leaves behind, which
// it would otherwise wait for and whose exit status it would return.
const killOnExit = "--kill-on-exit"

// command runs args inside the root of s: the container itself, its probes,
// preStop hooks and exec sessions, with prootFlags for proot itself. The caller
// sets the command's I/O.
func command(cfg Config, s containerSpec, args []string, prootFlags ...string) *exec.Cmd {
	s.Argv = args
	line := argv(cfg, s)
	cmd := exec.Command(line[0], append(prootFlags, line[1:]...)...)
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
// status.
func start(cfg Config, s containerSpec) (*exec.Cmd, error) {
	if err := os.MkdirAll(filepath.Dir(s.Log), 0o755); err != nil {
		return nil, err
	}
	file, err := openLog(s.Log)
	if err != nil {
		return nil, err
	}
	cmd := command(cfg, s, s.Argv, killOnExit)
	stdout, stdoutErr := openOutput(s, "stdout")
	stderr, stderrErr := openOutput(s, "stderr")
	if err = errors.Join(stdoutErr, stderrErr); err == nil {
		cmd.Stdout, cmd.Stderr = stdout.writer, stderr.writer
		err = cmd.Start()
	}
	// The container has its own descriptors; the agent's would keep the FIFOs from ending.
	stdout.writer.Close()
	stderr.writer.Close()
	if err != nil {
		stdout.reader.Close()
		stderr.reader.Close()
		file.Close()
		return nil, err
	}
	log := &runLog{path: s.Log, file: file}
	var streams sync.WaitGroup
	streams.Go(func() { copyLog(stdout.reader, log, "stdout") })
	streams.Go(func() { copyLog(stderr.reader, log, "stderr") })
	go func() {
		streams.Wait()
		log.file.Close()
	}()
	return cmd, nil
}

// output is the FIFO of one of a container's output streams. An end that was
// not opened is nil, which Close accepts.
type output struct{ reader, writer *os.File }

func openOutput(s containerSpec, stream string) (output, error) {
	fifo := s.Log + "." + stream
	os.Remove(fifo)
	if err := errors.Join(syscall.Mkfifo(fifo, 0o600), os.Chown(fifo, int(s.UID), int(s.GID))); err != nil {
		return output{}, err
	}
	// Non-blocking, so opening the read end does not wait for a writer.
	reader, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return output{}, err
	}
	writer, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	return output{reader, writer}, err
}
