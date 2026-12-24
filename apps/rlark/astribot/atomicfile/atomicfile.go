// Package atomicfile replaces a file whole.
package atomicfile

import (
	"os"
	"syscall"
)

// Write writes path by a rename, so that a reader, or a program started after a
// crash, finds the old file or the new one whole.
func Write(path string, data []byte, mode os.FileMode) error {
	if err := writeBeside(path, data, mode); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// Rewrite is Write for a file whose readers were let read the first one: written again, it keeps its mode and owner.
func Rewrite(path string, data []byte, firstMode os.FileMode) error {
	old, err := os.Stat(path)
	if err != nil {
		return Write(path, data, firstMode)
	}
	if err := writeBeside(path, data, old.Mode().Perm()); err != nil {
		return err
	}
	owner := old.Sys().(*syscall.Stat_t)
	if err := os.Lchown(path+".new", int(owner.Uid), int(owner.Gid)); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func writeBeside(path string, data []byte, mode os.FileMode) error {
	if err := os.WriteFile(path+".new", data, mode); err != nil {
		return err
	}
	// The umask or a leftover .new file can keep WriteFile's mode from applying.
	return os.Chmod(path+".new", mode)
}
