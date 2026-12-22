package containernode

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	osexec "os/exec"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/creack/pty"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/apimachinery/pkg/util/remotecommand"
	clientremotecommand "k8s.io/client-go/tools/remotecommand"
	statsv1alpha1 "k8s.io/kubelet/pkg/apis/stats/v1alpha1"
)

// serve is the node's kubelet API, reached by the API server's proxy for pod
// logs, exec and node stats. Only the API server's kubelet client and cluster
// administrators may call it, as the kubelet's own authorization allows.
func serve(ctx context.Context, cfg Config, c *cluster, p podFiles) error {
	started := metav1.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })

	mux.HandleFunc("GET /containerLogs/{namespace}/{pod}/{container}", func(w http.ResponseWriter, r *http.Request) { serveLogs(p, w, r) })
	mux.HandleFunc("GET /stats/summary", func(w http.ResponseWriter, r *http.Request) {
		var fs syscall.Statfs_t
		if err := syscall.Statfs(cfg.WorkDirectory, &fs); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		capacity, available := fs.Blocks*uint64(fs.Bsize), fs.Bavail*uint64(fs.Bsize)
		used, inodesUsed := (fs.Blocks-fs.Bfree)*uint64(fs.Bsize), fs.Files-fs.Ffree
		disk := &statsv1alpha1.FsStats{Time: metav1.Now(), CapacityBytes: &capacity, AvailableBytes: &available, UsedBytes: &used,
			Inodes: &fs.Files, InodesFree: &fs.Ffree, InodesUsed: &inodesUsed}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(statsv1alpha1.Summary{Node: statsv1alpha1.NodeStats{
			NodeName: cfg.NodeName, StartTime: started, Fs: disk, Runtime: &statsv1alpha1.RuntimeStats{ImageFs: disk}}})
	})

	mux.HandleFunc("/exec/{namespace}/{pod}/{container}", func(w http.ResponseWriter, r *http.Request) { serveExec(cfg, p, w, r) })

	tlsConfig := c.serving.Clone()
	tlsConfig.VerifyConnection = func(state tls.ConnectionState) error {
		subject := state.PeerCertificates[0].Subject
		if subject.CommonName == "kube-apiserver-kubelet-client" || slices.ContainsFunc(subject.Organization, func(o string) bool {
			return o == "system:masters" || o == "kubeadm:cluster-admins"
		}) {
			return nil
		}
		return fmt.Errorf("client %q may not use the kubelet API", subject.CommonName)
	}
	server := &http.Server{Addr: fmt.Sprintf(":%d", cfg.KubeletPort), Handler: mux, TLSConfig: tlsConfig, ReadHeaderTimeout: 30 * time.Second}
	context.AfterFunc(ctx, func() { server.Close() })
	if err := server.ListenAndServeTLS("", ""); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// podFiles is what the kubelet API needs of the pods the node runs (*pods).
type podFiles interface {
	logFile(namespace, name, container string, previous bool) (string, error)
	container(namespace, name, container string) (containerSpec, error)
}

// flushed sends each write at once, so a followed log arrives as it is written.
type flushed struct{ http.ResponseWriter }

func (f flushed) Write(data []byte) (int, error) {
	n, err := f.ResponseWriter.Write(data)
	http.NewResponseController(f.ResponseWriter).Flush()
	return n, err
}

// serveLogs answers a container's log as the kubelet does.
func serveLogs(p podFiles, w http.ResponseWriter, r *http.Request) {
	namespace, pod, container := r.PathValue("namespace"), r.PathValue("pod"), r.PathValue("container")
	// The API server passes PodLogOptions as query parameters.
	query := r.URL.Query()
	integer := func(name string) *int64 {
		if value, err := strconv.ParseInt(query.Get(name), 10, 64); err == nil {
			return &value
		}
		return nil
	}
	opts := corev1.PodLogOptions{Previous: query.Get("previous") == "true", Follow: query.Get("follow") == "true",
		Timestamps: query.Get("timestamps") == "true", TailLines: integer("tailLines"), LimitBytes: integer("limitBytes"),
		SinceSeconds: integer("sinceSeconds")}
	if since, err := time.Parse(time.RFC3339, query.Get("sinceTime")); err == nil {
		opts.SinceTime = &metav1.Time{Time: since}
	}
	path, err := p.logFile(namespace, pod, container, opts.Previous)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	// Follow while the client listens and the log is that of the
	// container's current, running run.
	follow := func() bool {
		current, err := p.logFile(namespace, pod, container, false)
		_, specErr := p.container(namespace, pod, container)
		return r.Context().Err() == nil && err == nil && specErr == nil && current == path
	}
	w.Header().Set("Content-Type", "text/plain")
	out := io.Writer(w)
	if opts.Follow {
		out = flushed{w}
	}
	readLog(path, opts, out, follow)
}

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
	stdin, stdout, stderr := streams[corev1.StreamTypeStdin], streams[corev1.StreamTypeStdout], streams[corev1.StreamTypeStderr]

	cmd := command(cfg, spec, query[corev1.ExecCommandParam])
	// A process the command left behind may keep stdout or stderr open. Output cut off here, also of a client that
	// reads slowly, ends in ErrWaitDelay and is reported as a failure.
	cmd.WaitDelay = time.Second
	if tty {
		cmd.SysProcAttr.Setpgid = false // pty.Start makes it a session leader instead
		var terminal *os.File
		if terminal, err = pty.Start(cmd); err == nil {
			defer terminal.Close()
			if stdin != nil {
				go io.Copy(terminal, stdin)
			}
			go func() {
				decoder := json.NewDecoder(streams[corev1.StreamTypeResize])
				var size clientremotecommand.TerminalSize
				for decoder.Decode(&size) == nil {
					pty.Setsize(terminal, &pty.Winsize{Rows: size.Height, Cols: size.Width})
				}
			}()
			io.Copy(stdout, terminal) // ends with EIO once the command and its children closed the terminal
			err = cmd.Wait()
		}
	} else {
		cmd.Stdout, cmd.Stderr = stdout, stderr
		if stdin != nil {
			// Not cmd.Stdin: Wait would wait for its copy to end, and the client may keep stdin open after the
			// command ended.
			var input io.WriteCloser
			if input, err = cmd.StdinPipe(); err == nil {
				go func() {
					io.Copy(input, stdin)
					input.Close()
				}()
			}
		}
		if err == nil {
			err = cmd.Run()
		}
	}

	status := metav1.Status{Status: metav1.StatusSuccess}
	var exit *osexec.ExitError
	switch {
	case errors.As(err, &exit):
		status = metav1.Status{Status: metav1.StatusFailure, Reason: remotecommand.NonZeroExitCodeReason,
			Message: fmt.Sprintf("command terminated with non-zero exit code: %v", err),
			Details: &metav1.StatusDetails{Causes: []metav1.StatusCause{{Type: remotecommand.ExitCodeCauseType, Message: strconv.Itoa(exit.ExitCode())}}}}
	case err != nil:
		status = metav1.Status{Status: metav1.StatusFailure, Reason: metav1.StatusReasonInternalError, Message: err.Error()}
	}
	json.NewEncoder(streams[corev1.StreamTypeError]).Encode(status)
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
