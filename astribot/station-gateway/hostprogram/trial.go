package hostprogram

import (
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// The marks beside the machine's program are what its keeper and the unit's
// guard (trial-guard.sh, which spells them out too) know of a trial, each the
// program's path with one of these after it:
//
//	begin     the program before is kept (.previous), this one is on .trial
//	judge     it stays: .trial, .interrupted and .trial-of-an-earlier-boot go
//	          it does not: .rejected, the one before comes back, .trial goes
//	takeBack  .trial is of another version: the one before comes back, .trial goes
//	guard     .trial is of an earlier boot: the one before comes back, .trial
//	          becomes .trial-of-an-earlier-boot; .interrupted the first time,
//	          .rejected the second
const (
	trialMark       = ".trial" // the digest on trial and the boot it began in
	trialOverMark   = ".trial-of-an-earlier-boot"
	previousProgram = ".previous"
	interruptedMark = ".interrupted" // the digest of the trial a restart cut short
	rejectedMark    = ".rejected"    // the digest that is not tried again
	failureMark     = ".failure"     // why the last pass failed
)

// trialMarks is what the marks say.
type trialMarks struct {
	onTrial  bool   // a trial has its mark, whatever that says
	trial    string // the digest on trial, "" for none
	rejected string // the digest that is not tried again
	failure  error  // why the last pass failed
}

// readMarks reads the trial before the rejection: judge writes them the other
// way round, so the pod's readiness never sees a failed trial as neither.
func (k *Keeper) readMarks() trialMarks {
	var marks trialMarks
	if mark, err := os.ReadFile(k.target + trialMark); err == nil {
		marks.onTrial = true
		marks.trial, _, _ = strings.Cut(strings.TrimSpace(string(mark)), " ")
	}
	rejected, _ := os.ReadFile(k.target + rejectedMark)
	marks.rejected = strings.TrimSpace(string(rejected))
	if failure, err := os.ReadFile(k.target + failureMark); err == nil {
		marks.failure = errors.New("the last pass failed: " + strings.TrimSpace(string(failure)))
	}
	return marks
}

// trialGuard is the unit's drop-in, read by systemd at boot: a trial of an
// earlier boot gives way to the program before it. The first trial a restart
// cuts short is tried again (interrupted), the second is the version's last
// (rejected). This boot's trials are the keeper's.
//
//go:embed trial-guard.sh
var trialGuard string

// guard writes the drop-in with the script on one line, as a container node
// reads it: each of its lines is a command of its own, with no single quote
// and no comment. systemd's "$$" is a "$".
func (k *Keeper) guard() error {
	script := strings.NewReplacer("PROGRAM", k.name, "\n", "; ", "$", "$$").Replace(strings.TrimSpace(trialGuard))
	content := "# Written by station-gateway --keep-host-program (station-agent-host).\n" +
		"[Service]\nExecStartPre=/bin/sh -c '" + script + "'\n"
	_, err := nodefile.Store(filepath.Join(k.dropIn, "10-trial.conf"), []byte(content), 0644)
	return err
}

// takeBack ends the trial of another version: the program before it is the known one.
func (k *Keeper) takeBack() (string, error) {
	if err := k.replaceProgram(k.target + previousProgram); err != nil {
		return "", err
	}
	if err := os.Remove(k.target + trialMark); err != nil {
		return "", err
	}
	return "took back an unfinished trial", nil
}

// judge ends the trial of this program: it stays, or the one before it comes back and this version is not tried again.
func (k *Keeper) judge(own string) (string, error) {
	if reason := k.awaitTrial(); reason != "" {
		if err := os.WriteFile(k.target+rejectedMark, []byte(own+"\n"), 0644); err != nil {
			return "", err
		}
		if err := k.replaceProgram(k.target + previousProgram); err != nil {
			return "", fmt.Errorf("%s, and the program before it could not be put back: %w", reason, err)
		}
		if err := os.Remove(k.target + trialMark); err != nil {
			return "", err
		}
		return "rejected", errors.New(reason + ": the program before it is back")
	}
	os.Remove(k.target + interruptedMark)
	os.Remove(k.target + trialOverMark)
	return "replaced", os.Remove(k.target + trialMark)
}

// begin puts this program in place of the machine's, the one before it kept
// as the previous, and on trial when it can be judged: a program that is not
// running cannot be made worse, and its successor cannot be judged by what
// the machine does without it.
func (k *Keeper) begin(own string) (bool, error) {
	if err := k.guard(); err != nil {
		return false, err
	}
	processes, err := k.running()
	if err != nil {
		return false, err
	}
	observed, err := os.Stat(k.observation)
	reconciling := err == nil && k.now().Sub(observed.ModTime()) < time.Minute
	judged := len(processes) > 0 && reconciling
	if err := copyProgram(k.target, k.target+previousProgram); err != nil {
		return false, err
	}
	if judged {
		boot, err := os.ReadFile(filepath.Join(k.proc, "sys/kernel/random/boot_id"))
		if err != nil {
			return false, err
		}
		if err = nodefile.Replace(k.target+trialMark, strings.NewReader(own+" "+strings.TrimSpace(string(boot))+"\n"), 0644); err != nil {
			return false, err
		}
	}
	return judged, k.replaceProgram(k.self)
}

// awaitTrial waits for one process of the new file that stays up and reconciles,
// and returns why there is none.
func (k *Keeper) awaitTrial() string {
	started, seen := k.now(), time.Time{}
	var serving map[int]bool // the processes of the new file, unchanged since seen
	for k.now().Sub(started) < k.wait {
		k.sleep(time.Second)
		processes, _ := k.running()
		maps.DeleteFunc(processes, func(_ int, current bool) bool { return !current })
		if len(processes) != 1 || !maps.Equal(processes, serving) {
			serving, seen = processes, k.now()
			continue
		}
		observed, err := os.Stat(k.observation)
		if k.now().Sub(seen) >= k.stay && err == nil && observed.ModTime().After(seen) {
			return ""
		}
	}
	if len(serving) == 0 {
		return "the new program was not running after " + k.wait.String()
	}
	return "the new program did not stay up and reconcile within " + k.wait.String()
}
