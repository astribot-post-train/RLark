package containernode

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	statsv1alpha1 "k8s.io/kubelet/pkg/apis/stats/v1alpha1"
)

// serve is the node's kubelet API, reached by the API server's proxy for pod
// logs, exec and node stats. Only the API server's kubelet client and cluster
// administrators may call it, as the kubelet's own authorization allows.
func serve(ctx context.Context, cfg Config, c *cluster, p podFiles) error {
	started := metav1.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	mux.HandleFunc("GET /containerLogs/{namespace}/{pod}/{container}", func(w http.ResponseWriter, r *http.Request) {
		serveLogs(p, w, r)
	})
	mux.HandleFunc("GET /stats/summary", func(w http.ResponseWriter, r *http.Request) { serveStats(cfg, started, w) })
	mux.HandleFunc("/exec/{namespace}/{pod}/{container}", func(w http.ResponseWriter, r *http.Request) { serveExec(cfg, p, w, r) })

	tlsConfig := c.serving.Clone()
	tlsConfig.VerifyConnection = allowedClient
	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.KubeletPort),
		Handler:           mux,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 30 * time.Second,
	}
	context.AfterFunc(ctx, func() { server.Close() })
	if err := server.ListenAndServeTLS("", ""); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// allowedClient lets in the API server and administrators.
func allowedClient(state tls.ConnectionState) error {
	subject := state.PeerCertificates[0].Subject
	administrator := slices.Contains(subject.Organization, "system:masters") ||
		slices.Contains(subject.Organization, "kubeadm:cluster-admins")
	if administrator || subject.CommonName == "kube-apiserver-kubelet-client" {
		return nil
	}
	return fmt.Errorf("client %q may not use the kubelet API", subject.CommonName)
}

// podFiles is what the kubelet API needs of the pods the node runs (*pods).
type podFiles interface {
	logFile(namespace, name, container string, previous bool) (string, error)
	container(namespace, name, container string) (containerSpec, error)
}

// serveStats answers the node's disk use, all the kubelet's summary there is without cgroups.
func serveStats(cfg Config, started metav1.Time, w http.ResponseWriter) {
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
