package rlarkctl

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"syscall"

	"github.com/gorilla/websocket"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// terminalMessage is a text frame of a worker's terminal that is not output; a binary frame is the keys, the screen or
// a file's content.
type terminalMessage struct {
	Type    string      `json:"type"`
	Rows    int         `json:"rows,omitempty"`
	Cols    int         `json:"cols,omitempty"`
	Path    string      `json:"path,omitempty"`
	Size    int64       `json:"size,omitempty"`
	Mode    os.FileMode `json:"mode,omitempty"`
	Success bool        `json:"success,omitempty"`
	Error   string      `json:"error,omitempty"`
	Message string      `json:"message,omitempty"`
}

var terminalExit = regexp.MustCompile(`(?i)(?:exec error: command terminated with exit code|terminal exited with code) (\d+)`)

// exitError is the shell's own status, which the command ends with.
func exitError(said string) error {
	found := terminalExit.FindStringSubmatch(said)
	if found == nil {
		return errors.New(said)
	}
	if code, _ := strconv.Atoi(found[1]); code != 0 {
		return fmt.Errorf("the shell ended with %d", code)
	}
	return nil
}

func (c *client) terminal(cmd *cobra.Command, pod string, query url.Values) (*websocket.Conn, error) {
	address := *c.base
	address.Scheme = map[string]string{"http": "ws", "https": "wss"}[address.Scheme]
	connection, response, err := websocket.DefaultDialer.DialContext(cmd.Context(), withQuery(address.String()+crds+"pods/"+url.PathEscape(pod)+"/terminal", query), http.Header{"Authorization": {"Bearer " + c.token}})
	if err != nil && response != nil {
		data, _ := io.ReadAll(response.Body)
		return nil, &apiError{response.StatusCode, string(data)}
	}
	return connection, err
}

// podTerminal is a worker's shell. At a terminal it is interactive; otherwise standard input is typed into the shell,
// which then ends.
func (o *options) podTerminal() *cobra.Command {
	var container, command string
	cmd := &cobra.Command{
		Use: "terminal <pod>", Short: "A shell in a worker", Args: cobra.ExactArgs(1),
		Example: `  rlarkctl pod terminal <pod>
  echo 'nvidia-smi' | rlarkctl pod terminal <pod>`,
		RunE: func(cmd *cobra.Command, args []string) (result error) {
			c, err := o.client()
			if err != nil {
				return err
			}
			connection, err := c.terminal(cmd, args[0], url.Values{"container": {container}, "command": {command}})
			if err != nil {
				return err
			}
			defer connection.Close()
			var writing sync.Mutex
			send := func(kind int, data []byte) error {
				writing.Lock()
				defer writing.Unlock()
				return connection.WriteMessage(kind, data)
			}
			if cmd.InOrStdin() == os.Stdin && term.IsTerminal(int(os.Stdin.Fd())) {
				restore, err := interactiveTerminal(send)
				if err != nil {
					return err
				}
				defer func() { result = errors.Join(result, restore()) }()
			}
			go pumpInput(cmd.InOrStdin(), send)
			return readTerminal(cmd.OutOrStdout(), connection)
		},
	}
	cmd.Flags().StringVar(&container, "container", "main", "The container")
	cmd.Flags().StringVar(&command, "command", "/bin/bash", "The shell")
	return cmd
}

// interactiveTerminal puts standard input in raw mode and tells the shell the window size, again whenever it changes.
func interactiveTerminal(send func(int, []byte) error) (restore func() error, err error) {
	terminal := int(os.Stdin.Fd())
	before, err := term.MakeRaw(terminal)
	if err != nil {
		return nil, err
	}
	resize := func() {
		if columns, rows, err := term.GetSize(terminal); err == nil {
			data, _ := json.Marshal(terminalMessage{Type: "resize", Rows: rows, Cols: columns})
			_ = send(websocket.TextMessage, data)
		}
	}
	resize()
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	go func() {
		for range resized {
			resize()
		}
	}()
	return func() error {
		signal.Stop(resized)
		if err := term.Restore(terminal, before); err != nil {
			return fmt.Errorf("restore terminal: %w", err)
		}
		return nil
	}, nil
}

// pumpInput types the input into the shell; at its end the shell is told to exit.
func pumpInput(input io.Reader, send func(int, []byte) error) {
	keys := make([]byte, 32<<10)
	for {
		n, err := input.Read(keys)
		if n > 0 && send(websocket.BinaryMessage, keys[:n]) != nil {
			return
		}
		if err != nil {
			_ = send(websocket.BinaryMessage, []byte("\nexit\n"))
			return
		}
	}
}

// readTerminal writes the shell's output until it ends, and returns how it ended.
func readTerminal(output io.Writer, connection *websocket.Conn) error {
	for {
		kind, data, err := connection.ReadMessage()
		if err != nil {
			var closed *websocket.CloseError
			if errors.As(err, &closed) && terminalExit.MatchString(closed.Text) {
				return exitError(closed.Text)
			}
			if websocket.IsCloseError(err, websocket.CloseNormalClosure) {
				return nil
			}
			return err
		}
		var message terminalMessage
		if kind == websocket.TextMessage && json.Unmarshal(data, &message) == nil && message.Type == "error" {
			return exitError(cmp.Or(message.Message, message.Error))
		}
		_, _ = output.Write(data)
	}
}

// nextTransferMessage reads to the next message about a file; content gets the binary frames on the way.
func nextTransferMessage(connection *websocket.Conn, content io.Writer) (terminalMessage, error) {
	for {
		kind, data, err := connection.ReadMessage()
		if err != nil {
			return terminalMessage{}, err
		}
		var message terminalMessage
		switch {
		case kind == websocket.BinaryMessage:
			if _, err := content.Write(data); err != nil {
				return message, err
			}
		case json.Unmarshal(data, &message) != nil:
		case message.Type == "error" || message.Error != "":
			return message, errors.New(cmp.Or(message.Error, message.Message))
		case message.Type != "":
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
			if err := connection.WriteJSON(terminalMessage{Type: "file-upload", Path: into, Size: info.Size(), Mode: 0o644}); err != nil {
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
			if err == nil {
				fmt.Fprintln(cmd.OutOrStdout(), "uploaded", into)
			}
			return err
		},
	}
}

func (o *options) podDownload() *cobra.Command {
	return &cobra.Command{
		Use: "download <pod> <path> [file]", Short: "Get a file out of a worker", Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := path.Base(args[1])
			if len(args) == 3 {
				out = args[2]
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
			if err := connection.WriteJSON(terminalMessage{Type: "file-download", Path: args[1]}); err != nil {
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
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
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
			fmt.Fprintln(cmd.OutOrStdout(), "downloaded", out)
			return nil
		},
	}
}
