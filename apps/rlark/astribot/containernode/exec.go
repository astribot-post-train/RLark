package containernode

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"time"

	"github.com/creack/pty"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/apimachinery/pkg/util/remotecommand"
	clientremotecommand "k8s.io/client-go/tools/remotecommand"
)

// serveExec runs a command in a container over SPDY with the remote command
// protocol v4 (what the API server speaks to kubelets): one stream per
// stdin, stdout, stderr and terminal resize, and an error stream that ends
// the session with a Status carrying the exit code.
func serveExec(cfg Config, p podFiles, w http.ResponseWriter, r *http.Request) {
	spec, err := p.container(r.PathValue("namespace"), r.PathValue("pod"), r.PathValue("container"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	query := r.URL.Query()
	tty := query.Get(corev1.ExecTTYParam) == "1"
	expected := 1 // the error stream
	for _, wanted := range []bool{query.Get(corev1.ExecStdinParam) == "1", query.Get(corev1.ExecStdoutParam) == "1",
		query.Get(corev1.ExecStderrParam) == "1" && !tty, tty} {
		if wanted {
			expected++
		}
	}
	conn, streams := acceptStreams(w, r, expected)
	if conn == nil {
		return
	}
	defer conn.Close()

	cmd := command(cfg, spec, query[corev1.ExecCommandParam])
	// A process the command left behind may keep stdout or stderr open. Output cut off here, also of a client that
	// reads slowly, ends in ErrWaitDelay and is reported as a failure.
	cmd.WaitDelay = time.Second
	if tty {
		err = runOnTerminal(cmd, streams)
	} else {
		err = runPiped(cmd, streams)
	}
	json.NewEncoder(streams[corev1.StreamTypeError]).Encode(execStatus(err))
}

// runOnTerminal runs cmd as the session leader of a terminal of its own, whose
// size follows the client's.
func runOnTerminal(cmd *exec.Cmd, streams map[string]httpstream.Stream) error {
	cmd.SysProcAttr.Setpgid = false // pty.Start makes it a session leader instead
	terminal, err := pty.Start(cmd)
	if err != nil {
		return err
	}
	defer terminal.Close()
	if stdin := streams[corev1.StreamTypeStdin]; stdin != nil {
		go io.Copy(terminal, stdin)
	}
	go func() {
		decoder := json.NewDecoder(streams[corev1.StreamTypeResize])
		var size clientremotecommand.TerminalSize
		for decoder.Decode(&size) == nil {
			pty.Setsize(terminal, &pty.Winsize{Rows: size.Height, Cols: size.Width})
		}
	}()
	io.Copy(streams[corev1.StreamTypeStdout], terminal) // ends with EIO once the command and its children closed the terminal
	return cmd.Wait()
}

func runPiped(cmd *exec.Cmd, streams map[string]httpstream.Stream) error {
	cmd.Stdout, cmd.Stderr = streams[corev1.StreamTypeStdout], streams[corev1.StreamTypeStderr]
	if stdin := streams[corev1.StreamTypeStdin]; stdin != nil {
		// Not cmd.Stdin: Wait would wait for its copy to end, and the client may keep stdin open after the
		// command ended.
		input, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		go func() {
			io.Copy(input, stdin)
			input.Close()
		}()
	}
	return cmd.Run()
}

// execStatus is how the protocol reports what running the command returned.
func execStatus(err error) metav1.Status {
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return metav1.Status{Status: metav1.StatusFailure, Reason: remotecommand.NonZeroExitCodeReason,
			Message: fmt.Sprintf("command terminated with non-zero exit code: %v", err),
			Details: &metav1.StatusDetails{Causes: []metav1.StatusCause{
				{Type: remotecommand.ExitCodeCauseType, Message: strconv.Itoa(exit.ExitCode())},
			}}}
	case err != nil:
		return metav1.Status{Status: metav1.StatusFailure, Reason: metav1.StatusReasonInternalError, Message: err.Error()}
	}
	return metav1.Status{Status: metav1.StatusSuccess}
}

// acceptStreams upgrades an exec request to SPDY and waits for the client's
// expected streams, by type. A nil connection means the request has been
// answered or the streams did not arrive in time.
func acceptStreams(w http.ResponseWriter, r *http.Request, expected int) (httpstream.Connection, map[string]httpstream.Stream) {
	if _, err := httpstream.Handshake(r, w, []string{remotecommand.StreamProtocolV4Name}); err != nil {
		return nil, nil // Handshake has answered
	}
	type created struct {
		stream    httpstream.Stream
		replySent <-chan struct{}
	}
	arrived := make(chan created, expected)
	conn := spdy.NewResponseUpgrader().UpgradeResponse(w, r, func(stream httpstream.Stream, replySent <-chan struct{}) error {
		arrived <- created{stream, replySent}
		return nil
	})
	if conn == nil {
		return nil, nil // UpgradeResponse has answered
	}
	streams := map[string]httpstream.Stream{}
	timeout := time.After(remotecommand.DefaultStreamCreationTimeout)
	for len(streams) < expected {
		select {
		case s := <-arrived:
			// Data on a stream may go out only after its reply.
			<-s.replySent
			streams[s.stream.Headers().Get(corev1.StreamType)] = s.stream
		case <-timeout:
			conn.Close()
			return nil, nil
		}
	}
	return conn, streams
}
