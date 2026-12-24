// Package hostprogram keeps the machine's own station-gateway at the version of
// this one, and takes the version before it back when the new one does not work.
package hostprogram

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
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

// New returns the keeper of the program at target, which the machine's unit
// names name. observation is the file its service rewrites, dropIn the
// directory of its unit's drop-ins, and api what the service is told of
// Station API.
func New(target, name, observation, dropIn string, api stationapi.Source) (*Keeper, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return &Keeper{self: self, target: target, name: name, observation: observation, dropIn: dropIn, api: api, proc: "/proc",
		wait: 2 * time.Minute, stay: 30 * time.Second,
		signal: func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }, sleep: time.Sleep, now: time.Now}, nil
}

// running lists the service's processes: pid and whether the file it was
// started from is still the one at its path.
func (k *Keeper) running() (map[int]bool, error) {
	entries, err := os.ReadDir(k.proc)
	if err != nil {
		return nil, err
	}
	file, err := os.Stat(k.target)
	if err != nil {
		return nil, err
	}
	// The machine's own processes are in the namespace of its first process.
	machine, err := os.Readlink(filepath.Join(k.proc, "1/ns/pid"))
	if err != nil {
		return nil, fmt.Errorf("see the machine's process namespace: %w", err)
	}
	found := map[int]bool{}
	for _, entry := range entries {
		process := filepath.Join(k.proc, entry.Name())
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !k.isService(process, machine) {
			continue
		}
		if found[pid], err = startedFrom(process, file); err != nil {
			return nil, fmt.Errorf("see what process %d runs: %w", pid, err)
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
	processes, err := k.running()
	if err != nil {
		return false, err
	}
	found := false
	for pid, current := range processes {
		if current {
			found = true
		} else if err := k.signal(pid); err != nil && !errors.Is(err, syscall.ESRCH) {
			return false, fmt.Errorf("end process %d: %w", pid, err)
		}
	}
	return found, nil
}

// replaceProgram puts the file in place of the machine's program and ends the
// processes of the one before it, which the unit then starts anew.
func (k *Keeper) replaceProgram(from string) error {
	program, err := os.Open(from)
	if err != nil {
		return err
	}
	defer program.Close()
	if err = nodefile.Replace(k.target, program, 0755); err != nil {
		return err
	}
	_, err = k.endOutdated()
	return err
}

// reconciling reports whether the service has written its observation lately.
func (k *Keeper) reconciling() bool {
	observed, err := os.Stat(k.observation)
	return err == nil && k.now().Sub(observed.ModTime()) < time.Minute
}

// Readiness is what the pod's readiness says: no trial stands, this
// version was not rejected, and a machine that has this version runs it.
func (k *Keeper) Readiness() error {
	own, err := Digest(k.self)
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
	theirs, err := Digest(k.target)
	if err != nil || theirs != own {
		return err
	}
	processes, err := k.running()
	if err != nil {
		return err
	}
	if !slices.Contains(slices.Collect(maps.Values(processes)), true) {
		return errors.New("the machine has this version and does not run it")
	}
	return nil
}

// pass does one round and says what state the machine is left in.
func (k *Keeper) pass() (string, error) {
	own, err := Digest(k.self)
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
		return k.takeBack()
	case marks.rejected == own:
		return "rejected", nil
	}
	theirs, err := Digest(k.target)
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
			address.Say("", k.keepStationAPI())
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

// keepStationAPI says what came of keeping the address of Station API.
func (k *Keeper) keepStationAPI() string {
	if err := k.api.Store(); err != nil {
		return "keep " + stationapi.FileName + ": " + err.Error()
	}
	return "keeping " + stationapi.FileName + " for " + k.api.URL
}

// Digest is the sha256 of the file, streamed through the hash: the programs it is used on are
// megabytes, read every few seconds by the keeper and its readiness probe.
func Digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
