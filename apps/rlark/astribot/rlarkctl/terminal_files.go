package rlarkctl

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"syscall"

	"github.com/gorilla/websocket"
	"github.com/spf13/cobra"
)

// nextTransferMessage reads to the next message about a file; content gets the binary frames on the way.
func nextTransferMessage(connection *websocket.Conn, content io.Writer) (terminalMessage, error) {
	for {
		kind, data, err := connection.ReadMessage()
		if err != nil {
			return terminalMessage{}, err
		}
		if kind == websocket.BinaryMessage {
			if _, err := content.Write(data); err != nil {
				return terminalMessage{}, err
			}
			continue
		}
		var message terminalMessage
		if json.Unmarshal(data, &message) != nil { // the shell's own text
			continue
		}
		if message.Type == "error" || message.Error != "" {
			return message, errors.New(cmp.Or(message.Error, message.Message))
		}
		if message.Type != "" {
			return message, nil
		}
	}
}

func (o *options) podUpload() *cobra.Command {
	return &cobra.Command{
		Use: "upload <pod> <file> [path]", Short: "Put a file into a worker (default: the shell's directory)", Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			file, err := os.Open(args[1])
			if err != nil {
				return err
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil {
				return err
			}
			into := "./" + filepath.Base(args[1])
			if len(args) == 3 {
				into = args[2]
			}
			if err := o.confirm(cmd, "Put "+args[1]+" into the worker "+args[0]+" as "+into+". A file there is replaced."); err != nil {
				return err
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			connection, err := c.terminal(cmd, args[0], nil)
			if err != nil {
				return err
			}
			defer connection.Close()
			if err := sendFile(connection, file, info.Size(), into); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "uploaded", into)
			return nil
		},
	}
}

// sendFile sends the file in chunks and waits until the worker says that it has it.
func sendFile(connection *websocket.Conn, file io.Reader, size int64, into string) error {
	if err := connection.WriteJSON(terminalMessage{Type: "file-upload", Path: into, Size: size, Mode: 0o644}); err != nil {
		return err
	}
	chunk := make([]byte, 32<<10)
	for {
		n, err := file.Read(chunk)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err := connection.WriteMessage(websocket.BinaryMessage, chunk[:n]); err != nil {
			return err
		}
	}
	if err := connection.WriteJSON(terminalMessage{Type: "file-upload-end"}); err != nil {
		return err
	}
	message, err := nextTransferMessage(connection, io.Discard)
	if err == nil && !message.Success {
		err = fmt.Errorf("the worker did not take the file (%s)", message.Type)
	}
	return err
}

func (o *options) podDownload() *cobra.Command {
	return &cobra.Command{
		Use: "download <pod> <path> [file]", Short: "Get a file out of a worker", Args: cobra.RangeArgs(2, 3),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			out := path.Base(args[1])
			if len(args) == 3 {
				out = args[2]
			}
			connection, err := c.terminal(cmd, args[0], nil)
			if err != nil {
				return err
			}
			defer connection.Close()
			if err := receiveFile(cmd.Context(), connection, args[1], out); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "downloaded", out)
			return nil
		}),
	}
}

// receiveFile gets the worker's file at from into the new file out; the part of a file that did not come whole is removed.
func receiveFile(ctx context.Context, connection *websocket.Conn, from, out string) error {
	if err := connection.WriteJSON(terminalMessage{Type: "file-download", Path: from}); err != nil {
		return err
	}
	started, err := nextTransferMessage(connection, io.Discard)
	if err != nil {
		return err
	}
	if started.Type != "file-download-start" {
		return fmt.Errorf("the worker answered %s", started.Type)
	}
	// An interrupt ends the transfer, and with it goes the part of the file that came.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	defer context.AfterFunc(ctx, func() { _ = connection.Close() })()
	file, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = nextTransferMessage(connection, file)
	written, _ := file.Seek(0, io.SeekCurrent)
	if err = errors.Join(err, file.Close()); err == nil && written != started.Size {
		err = fmt.Errorf("%d of %d bytes came", written, started.Size)
	}
	if err != nil {
		return errors.Join(err, os.Remove(out))
	}
	return nil
}
