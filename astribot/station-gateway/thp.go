package main

import "golang.org/x/sys/unix"

// Transparent huge pages set to "always" make every region the Go runtime
// touches a 2 MB page, which takes this program past its container's memory
// limit; it asks for ordinary pages.
func init() { _ = unix.Prctl(unix.PR_SET_THP_DISABLE, 1, 0, 0, 0) }
