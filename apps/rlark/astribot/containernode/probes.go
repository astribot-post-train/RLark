package containernode

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
)

// A running container's probes and lifecycle handlers.

// probeClient checks httpGet probes; like the kubelet it does not verify
// the container's certificate.
var probeClient = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}}

// probe runs the startup probe, then liveness and readiness, until the run
// ends. Without a startup probe the container counts as started at once, and
// without a readiness probe as ready.
func (w *podWorker) probe(ctx context.Context, pod *corev1.Pod, c *corev1.Container, st *container, spec containerSpec) {
	if c.StartupProbe != nil && !w.check(ctx, pod, c, st, spec, "Startup", c.StartupProbe) {
		return
	}
	// The run may have ended since the probe passed: its exit cleared these.
	w.mu.Lock()
	if ctx.Err() == nil {
		st.started, st.ready = true, c.ReadinessProbe == nil
	}
	w.mu.Unlock()
	w.notify()
	if c.LivenessProbe != nil {
		go w.check(ctx, pod, c, st, spec, "Liveness", c.LivenessProbe)
	}
	if c.ReadinessProbe != nil {
		w.check(ctx, pod, c, st, spec, "Readiness", c.ReadinessProbe)
	}
}

// check runs one probe every period with the kubelet's thresholds. A startup
// probe returns true on success; a failed startup or liveness probe restarts
// the container; readiness follows its result until the run ends.
func (w *podWorker) check(ctx context.Context, pod *corev1.Pod, c *corev1.Container, st *container, spec containerSpec, kind string, probe *corev1.Probe) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(time.Duration(probe.InitialDelaySeconds) * time.Second):
	}
	tick := time.NewTicker(time.Duration(probe.PeriodSeconds) * time.Second)
	defer tick.Stop()
	successes, failures := int32(0), int32(0)
	for {
		attempt, cancel := context.WithTimeout(ctx, time.Duration(probe.TimeoutSeconds)*time.Second)
		// gRPC probes have no handler here and always pass.
		err := w.action(attempt, c, spec, corev1.LifecycleHandler{Exec: probe.Exec, HTTPGet: probe.HTTPGet, TCPSocket: probe.TCPSocket})
		cancel()
		if ctx.Err() != nil {
			return false
		}
		if err == nil {
			successes, failures = successes+1, 0
		} else {
			successes, failures = 0, failures+1
			w.p.c.recorder.Eventf(pod, corev1.EventTypeWarning, "Unhealthy", "%s probe failed: %v", kind, err)
		}
		switch {
		case kind == "Startup" && successes >= probe.SuccessThreshold:
			return true
		case kind != "Readiness" && failures >= probe.FailureThreshold:
			grace := ptr.Deref(probe.TerminationGracePeriodSeconds, *pod.Spec.TerminationGracePeriodSeconds)
			w.kill(pod, c, st, time.Duration(grace)*time.Second, fmt.Sprintf("Container %s failed %s probe, will be restarted", c.Name, strings.ToLower(kind)))
			return false
		case kind == "Readiness" && (successes >= probe.SuccessThreshold || failures >= probe.FailureThreshold):
			w.mu.Lock()
			if ctx.Err() == nil {
				st.ready = err == nil
			}
			w.mu.Unlock()
			w.notify()
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

// action runs a probe or lifecycle handler against the container: exec in
// its root, or httpGet and tcpSocket on the node's address it shares.
func (w *podWorker) action(ctx context.Context, c *corev1.Container, spec containerSpec, h corev1.LifecycleHandler) error {
	switch {
	case h.Exec != nil:
		return runHandler(ctx, w.p.cfg, spec, h.Exec.Command)
	case h.HTTPGet != nil:
		address := net.JoinHostPort(cmp.Or(h.HTTPGet.Host, w.p.address), portNumber(c, h.HTTPGet.Port))
		return httpGet(ctx, address, h.HTTPGet)
	case h.TCPSocket != nil:
		address := net.JoinHostPort(cmp.Or(h.TCPSocket.Host, w.p.address), portNumber(c, h.TCPSocket.Port))
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
		if err != nil {
			return err
		}
		conn.Close()
	case h.Sleep != nil:
		_ = sleep(ctx, time.Duration(h.Sleep.Seconds)*time.Second)
	}
	return nil
}

// portNumber is a handler's port, which may be named after one of c's.
func portNumber(c *corev1.Container, port intstr.IntOrString) string {
	for _, named := range c.Ports {
		if port.Type == intstr.String && named.Name == port.StrVal {
			return strconv.Itoa(int(named.ContainerPort))
		}
	}
	return port.String()
}

func runHandler(ctx context.Context, cfg Config, spec containerSpec, args []string) error {
	cmd := command(cfg, spec, args)
	// The handler is over when its command is, with that status, as in start.
	cmd.Args = slices.Insert(cmd.Args, 1, "--kill-on-exit")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	// Killing proot alone leaves its tracees running and holding the output
	// pipe: the timeout kills the whole group and stops waiting for the pipe.
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })()
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(out.Bytes()))
	}
	return nil
}

func httpGet(ctx context.Context, address string, get *corev1.HTTPGetAction) error {
	url := fmt.Sprintf("%s://%s%s", strings.ToLower(string(get.Scheme)), address, get.Path)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	for _, header := range get.HTTPHeaders {
		request.Header.Set(header.Name, header.Value)
	}
	response, err := probeClient.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 400 {
		return fmt.Errorf("HTTP probe failed with statuscode: %d", response.StatusCode)
	}
	return nil
}
