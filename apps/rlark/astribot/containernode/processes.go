package containernode

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// markerVariable is set in every process of a container to "<pod uid>/<container>".
// Without PID namespaces or cgroups it is how the node finds a container's
// processes, also those that left its process group or outlived the agent.
const markerVariable = "RLARK_CONTAINER_NODE_ID"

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
		if marker, ok := processMarker(dir); ok {
			markers[pid] = marker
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

// processMarker is the marker of the process whose /proc directory is dir: of
// a container's proot by the root on its command line, else by its environment.
func processMarker(dir string) (marker string, ok bool) {
	cmdline, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
	args := strings.Split(string(cmdline), "\x00")
	if i := slices.Index(args, "-r"); i > 0 && i+1 < len(args) && filepath.Base(args[0]) == "proot" {
		if m := prootRoot.FindStringSubmatch(args[i+1]); m != nil {
			return m[1] + "/" + m[2], true
		}
	}
	environ, _ := os.ReadFile(filepath.Join(dir, "environ"))
	for variable := range strings.SplitSeq(string(environ), "\x00") {
		if value, found := strings.CutPrefix(variable, markerVariable+"="); found {
			marker, ok = value, true // the last one, as in the process
		}
	}
	return marker, ok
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
