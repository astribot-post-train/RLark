package containernode

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// file is one file of a rendered volume.
type file struct {
	data []byte
	mode os.FileMode
}

// writeAtomic is the kubelet's atomic writer: files go to a new version
// directory, "..data" is switched to it by one rename, and every top-level
// name is a symlink through "..data", so a reader never sees a mix of versions.
// The version is named after the content, so an unchanged volume is not rewritten.
func writeAtomic(dir string, files map[string]file) error {
	version := contentVersion(files)
	if target, _ := os.Readlink(filepath.Join(dir, "..data")); target == version {
		return nil
	}
	if err := os.RemoveAll(filepath.Join(dir, version)); err != nil {
		return err
	}
	if err := writeFiles(filepath.Join(dir, version), files); err != nil {
		return err
	}
	os.Remove(filepath.Join(dir, "..data_tmp"))
	if err := os.Symlink(version, filepath.Join(dir, "..data_tmp")); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(dir, "..data_tmp"), filepath.Join(dir, "..data")); err != nil {
		return err
	}
	return linkNames(dir, version, files)
}

func contentVersion(files map[string]file) string {
	sum := sha256.New()
	for _, path := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(sum, "%s\x00%o\x00%d\x00", path, files[path].mode, len(files[path].data))
		sum.Write(files[path].data)
	}
	return "..v" + hex.EncodeToString(sum.Sum(nil))[:16]
}

func writeFiles(dir string, files map[string]file) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for path, file := range files {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, file.data, file.mode); err != nil {
			return err
		}
		if err := os.Chmod(full, file.mode); err != nil { // WriteFile's mode is cut by the umask
			return err
		}
	}
	return nil
}

// linkNames links the top-level names of files through "..data" and removes
// what else an earlier version left in dir.
func linkNames(dir, version string, files map[string]file) error {
	kept := map[string]bool{"..data": true, version: true}
	for path := range files {
		name, _, _ := strings.Cut(path, "/")
		kept[name] = true
		if _, err := os.Lstat(filepath.Join(dir, name)); os.IsNotExist(err) {
			if err := os.Symlink(filepath.Join("..data", name), filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !kept[entry.Name()] {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
