// Package atomicfile replaces a file whole.
package atomicfile

import "os"

// Write writes path by a rename, so that a reader, or a program started after a
// crash, finds the old file or the new one whole.
func Write(path string, data []byte, mode os.FileMode) error {
	if err := os.WriteFile(path+".new", data, mode); err != nil {
		return err
	}
	// The umask or a leftover .new file can keep WriteFile's mode from applying.
	if err := os.Chmod(path+".new", mode); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
