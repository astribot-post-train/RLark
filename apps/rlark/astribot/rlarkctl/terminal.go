package rlarkctl

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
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
