package hostprogram

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// processes are the pids of the service: those started from the file that is
// at the program's path now, and those of one before it.
type processes struct{ current, outdated []int }

func (k *Keeper) running() (processes, error) {
	entries, err := os.ReadDir(k.proc)
	if err != nil {
		return processes{}, err
	}
	file, err := os.Stat(k.target)
	if err != nil {
		return processes{}, err
	}
	// The machine's own processes are in the namespace of its first process.
	machine, err := os.Readlink(filepath.Join(k.proc, "1/ns/pid"))
	if err != nil {
		return processes{}, fmt.Errorf("see the machine's process namespace: %w", err)
	}
	var found processes
	for _, entry := range entries {
		process := filepath.Join(k.proc, entry.Name())
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !k.isService(process, machine) {
			continue
		}
		current, err := startedFrom(process, file)
		if err != nil {
			return processes{}, fmt.Errorf("see what process %d runs: %w", pid, err)
		}
		if current {
			found.current = append(found.current, pid)
		} else {
			found.outdated = append(found.outdated, pid)
		}
	}
	return found, nil
}

// isService is whether the process runs the service's program in the machine's
// own process namespace. The pod sees every container's processes too: a
// program of the same path inside one of them (a node of a cluster run in
// containers, say) is not the machine's service.
func (k *Keeper) isService(process, machine string) bool {
	cmdline, err := os.ReadFile(filepath.Join(process, "cmdline"))
	if program, _, _ := strings.Cut(string(cmdline), "\x00"); err != nil || program != k.name {
		return false
	}
	namespace, err := os.Readlink(filepath.Join(process, "ns/pid"))
	return err == nil && namespace == machine
}

// startedFrom is whether the process was started from the file. Its exe leads
// to the file it was started from, also when another file has taken its path
// since. Under proot (a container node) that file is not found: proot looks
// the kernel's "<path> (deleted)" up in the container.
func startedFrom(process string, file os.FileInfo) (bool, error) {
	exe, err := os.Stat(filepath.Join(process, "exe"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && os.SameFile(exe, file), err
}

// endOutdated tells every process of a file that is no longer at the path to
// end, and reports whether one of the file that is there runs.
func (k *Keeper) endOutdated() (bool, error) {
	service, err := k.running()
	if err != nil {
		return false, err
	}
	for _, pid := range service.outdated {
		if err := k.signal(pid); err != nil && !errors.Is(err, syscall.ESRCH) {
			return false, fmt.Errorf("end process %d: %w", pid, err)
		}
	}
	return len(service.current) > 0, nil
}
