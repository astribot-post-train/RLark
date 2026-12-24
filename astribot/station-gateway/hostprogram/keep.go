// Package hostprogram keeps the machine's own station-gateway at the version of
// this one, and takes the version before it back when the new one does not work.
package hostprogram

import (
	"errors"
	"os"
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
