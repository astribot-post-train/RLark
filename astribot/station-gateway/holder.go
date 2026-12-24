package main

import (
	"bytes"
	"os"
	"path/filepath"
)

// Who holds the machine: its vendor, and what may restart it.

// vendorMark is there while the vendor holds the machine.
const vendorMark = "/run/rlark/in-use/vendor"

func vendorHolds() bool {
	_, err := os.Stat(vendorMark)
	return err == nil
}

// robotOwner is the Addon that restarts an S1U: a machine it owns is a robot.
const robotOwner = "s1u-robot"

// restartOwner is what restarts this machine, as the file beside the node's
// key names it; "" is a person.
func restartOwner(directory string) string {
	declared, _ := os.ReadFile(filepath.Join(directory, "restart-owner"))
	return string(bytes.TrimSpace(declared))
}
