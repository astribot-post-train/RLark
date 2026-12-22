package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The program fails when the unit it started failed, after the last line of the unit's log.
func TestAsUnitFailsWithItsScript(t *testing.T) {
	logFile := os.Getenv("TEST_UNIT_LOG")
	if logFile != "" {
		asUnit("rlark-test", logFile, nil, []string{"script.sh"})
		os.Exit(0)
	}
	bin := t.TempDir()
	logFile = filepath.Join(bin, "unit.log")
	for name, body := range map[string]string{
		"systemd-run": "",
		"systemctl":   `[ "$1" != is-active ] || { echo "FAILED: the last line" >> ` + logFile + `; echo "$TEST_STATE"; }`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for state, fails := range map[string]bool{"failed": true, "inactive": false} {
		command := exec.Command(os.Args[0], "-test.run=^TestAsUnitFailsWithItsScript$")
		command.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "TEST_UNIT_LOG="+logFile, "TEST_STATE="+state)
		output, err := command.CombinedOutput()
		if (err != nil) != fails || !strings.Contains(string(output), "the last line") {
			t.Errorf("a unit that ended %s: %v\n%s", state, err, output)
		}
	}
}
