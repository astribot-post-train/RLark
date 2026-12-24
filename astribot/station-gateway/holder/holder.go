// Package holder tells who holds the machine: its vendor, and what may restart it.
package holder

import (
	"bytes"
	"os"
	"path/filepath"
)

// vendorMark is there while the vendor holds the machine.
const vendorMark = "/run/rlark/in-use/vendor"

// Vendor is whether the vendor holds the machine.
func Vendor() bool {
	_, err := os.Stat(vendorMark)
	return err == nil
}

// Robot is the Addon that restarts an S1U: a machine it owns is a robot.
const Robot = "s1u-robot"

// RestartOwner is what restarts this machine, as the file beside the node's
// key names it; "" is a person.
func RestartOwner(directory string) string {
	declared, _ := os.ReadFile(filepath.Join(directory, "restart-owner"))
	return string(bytes.TrimSpace(declared))
}
