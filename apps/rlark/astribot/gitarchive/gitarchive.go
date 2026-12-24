// Package gitarchive reads what `git archive <commit>` writes.
package gitarchive

import (
	"archive/tar"
	"errors"
	"io"
)

// Read gives each entry of the archive to each, in the archive's order, and returns the commit it is of, which the
// archive's own header names.
func Read(archive io.Reader, each func(header *tar.Header, content io.Reader) error) (string, error) {
	commit := ""
	reader := tar.NewReader(archive)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if header.Typeflag == tar.TypeXGlobalHeader {
			commit = header.PAXRecords["comment"]
			continue
		}
		if err := each(header, reader); err != nil {
			return "", err
		}
	}
	if commit == "" {
		return "", errors.New("the archive names no commit in its header: it is not what `git archive <commit>` writes")
	}
	return commit, nil
}
