// Package hostprogram keeps the machine's own station-gateway at the version of
// this one, and takes the version before it back when the new one does not work.
package hostprogram

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// Keeper keeps the machine's own station-gateway service at the version of
// the image of the station-agent-host DaemonSet it runs in. Replacing the
// program does not touch the tunnel (the device is the kernel's); the unit
// (Restart=always) starts the new file. A new program on trial that does not
// stay up and reconcile within the wait is replaced by the one before it and
// not tried again. A machine restarted during a trial takes the old program
// back by itself (trialGuard): the tunnel may be its only way to the cluster.
type Keeper struct {
	self        string // this program's own file
	target      string // the machine's program as this container sees it
	name        string // the same file as the machine's unit names it
	observation string // the file the service rewrites with every good pass
	dropIn      string // the directory of the unit's drop-ins
	api         stationapi.Source
	proc        string
	wait, stay  time.Duration
	signal      func(pid int) error
	sleep       func(time.Duration)
	now         func() time.Time
}

func New(target, name, observation, dropIn string, api stationapi.Source) (*Keeper, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return &Keeper{self: self, target: target, name: name, observation: observation, dropIn: dropIn, api: api, proc: "/proc",
		wait: 2 * time.Minute, stay: 30 * time.Second,
		signal: func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }, sleep: time.Sleep, now: time.Now}, nil
}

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

// replaceProgram puts the file in place of the machine's program and ends the
// processes of the one before it, which the unit then starts anew.
func (k *Keeper) replaceProgram(from string) error {
	if err := copyProgram(from, k.target); err != nil {
		return err
	}
	_, err := k.endOutdated()
	return err
}

func copyProgram(from, to string) error {
	program, err := os.Open(from)
	if err != nil {
		return err
	}
	defer program.Close()
	return nodefile.Replace(to, program, 0755)
}

// Readiness is what the pod's readiness says: no trial stands, this
// version was not rejected, and a machine that has this version runs it.
func (k *Keeper) Readiness() error {
	own, err := digest.File(k.self)
	if err != nil {
		return err
	}
	switch marks := k.readMarks(); {
	case marks.rejected == own:
		return errors.New("this version was rejected on this machine")
	case marks.onTrial:
		return errors.New("a new program is on trial")
	case marks.failure != nil:
		return marks.failure
	}
	theirs, err := digest.File(k.target)
	if err != nil || theirs != own {
		return err
	}
	service, err := k.running()
	if err != nil {
		return err
	}
	if len(service.current) == 0 {
		return errors.New("the machine has this version and does not run it")
	}
	return nil
}

// pass does one round and says what state the machine is left in.
func (k *Keeper) pass() (string, error) {
	own, err := digest.File(k.self)
	if err != nil {
		return "", err
	}
	switch marks := k.readMarks(); {
	case marks.trial == own:
		// A trial this program began and did not see the end of.
		if _, err = k.endOutdated(); err != nil {
			return "", err
		}
		return k.judge(own)
	case marks.trial != "":
		if err := k.takeBack(); err != nil {
			return "", err
		}
		return "took back an unfinished trial", nil
	case marks.rejected == own:
		return "rejected", nil
	}
	theirs, err := digest.File(k.target)
	if err != nil {
		return "", err
	}
	if theirs == own {
		if running, err := k.endOutdated(); err != nil || running {
			return "kept", err
		}
		return "kept, waiting for the service to start it", nil
	}
	onTrial, err := k.begin(own)
	if err != nil {
		return "", err
	}
	if !onTrial {
		return "replaced; the program before it was not running, so this one was not judged", nil
	}
	return k.judge(own)
}

// markFailure keeps what the last pass could not do beside the program, for
// the pod's readiness and for whoever looks at the machine.
func (k *Keeper) markFailure(failure error) {
	if failure == nil {
		os.Remove(k.target + failureMark)
		return
	}
	log.Printf("keep %s: %v", k.name, failure)
	if err := os.WriteFile(k.target+failureMark, []byte(failure.Error()+"\n"), 0644); err != nil {
		log.Printf("keep %s: %v", k.name, err)
	}
}

// Run does a pass every 30 s until stop.
func (k *Keeper) Run(stop <-chan os.Signal) {
	var state, address statelog.Last
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		// Not part of the pass: the program is replaced whether or not the
		// machine can be told where Station API is, and the other way round.
		if k.api.Directory != "" {
			kept := "keeping " + nodeapi.PointerFile + " for " + k.api.URL
			if err := k.api.Store(); err != nil {
				kept = "keep " + nodeapi.PointerFile + ": " + err.Error()
			}
			address.Say("", kept)
		}
		next, err := k.pass()
		k.markFailure(err)
		if next != "" {
			state.Say(k.name+": ", next)
		}
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}
