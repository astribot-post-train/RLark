package rlarkctl

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

// answerRoom is more than any answer with a secret takes. A token is replaced before its answer is written: on a full
// disk both the earlier and the new one would be lost.
const answerRoom = 64 << 10

// writeOut writes what get gets to a new file only its owner reads, or with - or no --out to the output. once is of an
// answer that is not given again.
func writeOut(cmd *cobra.Command, out string, once bool, get func() (io.ReadCloser, error)) error {
	if out == "" && cmd.Flags().Changed("out") {
		return errors.New("--out names no file (-: the terminal)")
	}
	if out != "" && out != "-" {
		return writeNewFile(out, once, get)
	}
	from, err := get()
	if err != nil {
		return err
	}
	defer from.Close()
	_, err = io.Copy(cmd.OutOrStdout(), from)
	return err
}

// writeNewFile makes the file before the request, and with once the room for the answer too: what cannot be kept is not
// asked for. Without an answer no file is left.
func writeNewFile(out string, once bool, get func() (io.ReadCloser, error)) error {
	file, err := newFile(out)
	if err != nil {
		return err
	}
	unanswered := func(err error) error { return errors.Join(err, file.Close(), os.Remove(out)) }
	if once {
		if err := reserve(file); err != nil {
			return unanswered(err)
		}
	}
	from, err := get()
	if err != nil {
		return unanswered(err)
	}
	defer from.Close()
	written, err := io.Copy(file, from)
	return errors.Join(err, file.Truncate(written), file.Close())
}

// newFile makes a file that only its owner reads. One that is there stays as it is, and is an error.
func newFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}

// writeWhole has write fill the file. An interrupt ends it, and a file that did not come whole is removed.
func writeWhole(ctx context.Context, file *os.File, write func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := errors.Join(write(ctx), file.Close()); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}

// reserve takes the room for an answer on the disk; what the answer leaves of it is cut off afterwards.
func reserve(file *os.File) error {
	_, err := file.Write(make([]byte, answerRoom))
	_, atStart := file.Seek(0, io.SeekStart)
	return errors.Join(err, file.Sync(), atStart)
}
