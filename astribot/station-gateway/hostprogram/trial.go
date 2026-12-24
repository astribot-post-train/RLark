package hostprogram

import (
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// The marks beside the machine's program are what its keeper and the unit's
// guard (trial-guard.sh, which spells them out too) know of a trial, each the
// program's path with one of these after it:
//
//	begin     the program before is kept (.previous), this one is on .trial
//	judge     it stays: .trial and .interrupted go
//	          it does not: .rejected, the one before comes back, .trial goes
//	takeBack  .trial is of another version: the one before comes back, .trial goes
//	guard     .trial is of an earlier boot: the one before comes back, then
//	          .interrupted the first time, .rejected the second, .trial goes
const (
	trialMark       = ".trial" // the digest on trial and the boot it began in
	previousProgram = ".previous"
	interruptedMark = ".interrupted" // the digest of the trial a restart cut short
	rejectedMark    = ".rejected"    // the digest that is not tried again
	failureMark     = ".failure"     // why the last pass failed
	guardScript     = ".trial-guard.sh"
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

//go:embed trial-guard.sh
var trialGuard string

// guard lays the script beside the program, before the unit's drop-in that
// runs it: a start whose script is not there would fail. A container node
// reads the drop-in line by line, so its command stays on one.
func (k *Keeper) guard() error {
	if _, err := nodefile.Store(k.target+guardScript, []byte(trialGuard), 0755); err != nil {
		return err
	}
	content := "# Written by station-gateway --keep-host-program (station-agent-host).\n" +
		"[Service]\nExecStartPre=/bin/sh " + k.name + guardScript + " " + k.name + "\n"
	_, err := nodefile.Store(filepath.Join(k.dropIn, "10-trial.conf"), []byte(content), 0644)
	return err
}

// takeBack ends the trial on the machine: the program before it is the known one.
func (k *Keeper) takeBack() error {
	if err := k.replaceProgram(k.target + previousProgram); err != nil {
		return fmt.Errorf("the program before it could not be put back: %w", err)
	}
	return os.Remove(k.target + trialMark)
}

// judge ends the trial of this program: it stays, or the one before it comes back and this version is not tried again.
func (k *Keeper) judge(own string) (string, error) {
	if reason := k.awaitTrial(); reason != "" {
		if err := os.WriteFile(k.target+rejectedMark, []byte(own+"\n"), 0644); err != nil {
			return "", err
		}
		if err := k.takeBack(); err != nil {
			return "", fmt.Errorf("%s, and %w", reason, err)
		}
		return "rejected", errors.New(reason + ": the program before it is back")
	}
	os.Remove(k.target + interruptedMark)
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
	service, err := k.running()
	if err != nil {
		return false, err
	}
	observed, err := os.Stat(k.observation)
	reconciling := err == nil && k.now().Sub(observed.ModTime()) < time.Minute
	judged := len(service.current)+len(service.outdated) > 0 && reconciling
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
	var serving []int // the processes of the new file, unchanged since seen
	for k.now().Sub(started) < k.wait {
		k.sleep(time.Second)
		service, _ := k.running()
		if len(service.current) != 1 || !slices.Equal(service.current, serving) {
			serving, seen = service.current, k.now()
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
