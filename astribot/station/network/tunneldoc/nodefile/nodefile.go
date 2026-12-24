// Package nodefile replaces files that other programs, or this one after a
// crash, read: they see the file before or the file after, never a part of one.
package nodefile

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Store makes the file at path hold content, and says whether it was
// written: a file that holds it already is left as it is.
func Store(path string, content []byte, mode os.FileMode) (bool, error) {
	if had, err := os.ReadFile(path); err == nil && bytes.Equal(had, content) {
		return false, nil
	}
	err := Replace(path, bytes.NewReader(content), mode)
	return err == nil, err
}

// Replace puts what content reads at path in one rename. Content is
// streamed: a program copied this way is not held in memory, which the
// container of station-gateway's keeper limits (a machine of many cores and
// processes has little room left under them).
func Replace(path string, content io.Reader, mode os.FileMode) error {
	return replace(path, content, func(f *os.File) error { return f.Chmod(mode) })
}

// Rewrite is Replace for a file whose readers were let read the first one:
// written again, it keeps its mode and owner.
func Rewrite(path string, content io.Reader, firstMode os.FileMode) error {
	old, err := os.Stat(path)
	if err != nil {
		return Replace(path, content, firstMode)
	}
	owner := old.Sys().(*syscall.Stat_t)
	return replace(path, content, func(f *os.File) error {
		if err := f.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
		return f.Chmod(old.Mode().Perm())
	})
}

func replace(path string, content io.Reader, admit func(*os.File) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".station-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = admit(f); err == nil {
		_, err = io.Copy(f, content)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
