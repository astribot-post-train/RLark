package main

import "syscall"

// Transparent huge pages set to "always" make every region the Go runtime
// touches a 2 MB page, which takes this program past its container's memory
// limit; it asks for ordinary pages.
func init() {
	const prSetTHPDisable = 41
	syscall.Syscall6(syscall.SYS_PRCTL, prSetTHPDisable, 1, 0, 0, 0, 0)
}
