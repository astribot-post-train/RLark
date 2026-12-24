package containernode

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
)

// A container's run: its process started from the image, its probes and
// lifecycle handlers.

// startContainer creates and starts one run of c. A failed attempt leaves c
// waiting with the kubelet's reason and retries after the back-off.
func (w *podWorker) startContainer(pod *corev1.Pod, c *corev1.Container, st *container) {
	recorder := w.p.c.recorder
	fail := func(reason string, err error) {
		w.mu.Lock()
		st.state = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: err.Error()}}
		st.backOff()
		w.mu.Unlock()
		recorder.Eventf(pod, corev1.EventTypeWarning, "Failed", "%s: %v", reason, err)
	}
	w.mu.Lock()
	st.state.Waiting = &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}
	w.mu.Unlock()

	// The image stays in the cache until the container has its copy.
	w.p.images.mu.RLock()
	defer w.p.images.mu.RUnlock()
	recorder.Eventf(pod, corev1.EventTypeNormal, "Pulling", "Pulling image %q", c.Image)
	img, err := w.p.images.pull(w.start, pod, c.Image, c.ImagePullPolicy)
	if err != nil {
		reason := "ErrImagePull"
		if st.backoff > 0 {
			reason = "ImagePullBackOff"
		}
		fail(reason, err)
		return
	}
	recorder.Eventf(pod, corev1.EventTypeNormal, "Pulled", "Pulled image %q (%s)", c.Image, img.Digest)

	gpuLimit := c.Resources.Limits["nvidia.com/gpu"]
	indices, err := w.p.gpus.assign(pod.UID, c.Name, int(gpuLimit.Value()))
	if err != nil {
		fail("CreateContainerError", err)
		return
	}
	dir := filepath.Join(w.dir, "containers", c.Name)
	gpuBinds, err := w.p.gpus.binds(indices, filepath.Join(dir, "dev"))
	if err != nil {
		fail("CreateContainerError", err)
		return
	}
	spec, err := w.process(pod, c, img)
	if err != nil {
		fail("CreateContainerConfigError", err)
		return
	}
	w.mu.Lock()
	restarts := st.restarts
	if st.ran {
		restarts++
	}
	w.mu.Unlock()
	// The root at its own path too: /proc/self/maps, which proot does not
	// translate, names the loaded libraries by their paths here, and programs
	// open them again by those (vLLM finds libcudart so).
	spec.Root = filepath.Join(dir, "rootfs")
	spec.Binds = slices.Concat(gpuBinds, spec.Binds, [][2]string{{spec.Root, spec.Root}})
	spec.Marker = string(pod.UID) + "/" + c.Name
	spec.Log = filepath.Join(w.dir, "logs", c.Name, fmt.Sprintf("%d.log", restarts))
	removeOldLogs(filepath.Dir(spec.Log), restarts)
	if err := w.prepareRoot(img, spec, len(indices) > 0); err != nil {
		fail("CreateContainerError", err)
		return
	}
	recorder.Eventf(pod, corev1.EventTypeNormal, "Created", "Created container %s", c.Name)
	cmd, err := start(w.p.cfg, spec)
	if err != nil {
		fail("RunContainerError", err)
		return
	}
	recorder.Eventf(pod, corev1.EventTypeNormal, "Started", "Started container %s", c.Name)

	startedAt := metav1.Now().Rfc3339Copy()
	id := fmt.Sprintf("proot://%s/%d", spec.Marker, restarts)
	exited := make(chan struct{})
	probes, stopProbes := context.WithCancel(context.Background())
	w.mu.Lock()
	st.state = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: startedAt}}
	st.spec, st.id, st.imageID, st.proot, st.exited, st.restarts, st.ran = spec, id, img.Digest, cmd.Process.Pid, exited, restarts, true
	w.mu.Unlock()
	go w.await(cmd, st, startedAt, id, exited, stopProbes)
	go w.probe(probes, pod, c, st, spec)
}

// await records how a run ended once its process exits, stops its probes and
// wakes the worker to apply the restart policy.
func (w *podWorker) await(cmd *exec.Cmd, st *container, startedAt metav1.Time, id string, exited chan struct{}, stopProbes context.CancelFunc) {
	cmd.Wait() // the exit status is in ProcessState
	status := cmd.ProcessState.Sys().(syscall.WaitStatus)
	code := int32(status.ExitStatus())
	if status.Signaled() {
		code = 128 + int32(status.Signal())
	}
	reason := "Completed"
	if code != 0 {
		reason = "Error"
	}
	stopProbes()
	w.mu.Lock()
	st.state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code, Reason: reason,
		StartedAt: startedAt, FinishedAt: metav1.Now().Rfc3339Copy(), ContainerID: id}}
	st.ready, st.started = false, false
	w.mu.Unlock()
	close(exited)
	w.notify()
}

// process is what c runs and how: its command, environment, user and the
// binds of the pod's files and volumes.
func (w *podWorker) process(pod *corev1.Pod, c *corev1.Container, img image) (containerSpec, error) {
	env, vars, err := w.p.volumes.environment(w.start, pod, c, img, w.p.address)
	if err != nil {
		return containerSpec{}, err
	}
	if hca := c.Resources.Limits["rdma/hca"]; !hca.IsZero() && !w.p.cfg.RDMA.Available {
		// The HCAs cannot be opened here: NCCL would fail on them, so it uses
		// sockets on the interface the other nodes reach.
		env = slices.DeleteFunc(env, func(e string) bool {
			name, _, _ := strings.Cut(e, "=")
			return strings.HasPrefix(name, "NCCL_IB_") || slices.Contains([]string{"NCCL_NET", "NCCL_SOCKET_IFNAME", "GLOO_SOCKET_IFNAME"}, name)
		})
		iface := w.p.cfg.RDMA.SocketInterface
		env = append(env, "NCCL_NET=Socket", "NCCL_SOCKET_IFNAME="+iface, "GLOO_SOCKET_IFNAME="+iface)
	}

	// Command and args see the variables env expansion sees, as with the kubelet.
	expandAll := func(in []string) []string {
		out := make([]string, len(in))
		for i, s := range in {
			out[i] = expand(s, vars)
		}
		return out
	}
	command := slices.Concat(img.Config.Entrypoint, img.Config.Cmd)
	switch {
	case len(c.Command) > 0:
		command = slices.Concat(expandAll(c.Command), expandAll(c.Args))
	case len(c.Args) > 0:
		command = slices.Concat(img.Config.Entrypoint, expandAll(c.Args))
	}

	uid, gid, err := imageUser(img.Root, img.Config.User)
	if err != nil {
		return containerSpec{}, fmt.Errorf("image user %q: %w", img.Config.User, err)
	}
	for _, sc := range []*corev1.SecurityContext{{RunAsUser: pod.Spec.SecurityContext.RunAsUser, RunAsGroup: pod.Spec.SecurityContext.RunAsGroup}, c.SecurityContext} {
		if sc != nil && sc.RunAsUser != nil {
			uid = *sc.RunAsUser
		}
		if sc != nil && sc.RunAsGroup != nil {
			gid = *sc.RunAsGroup
		}
	}

	hosts, err := os.ReadFile("/etc/hosts")
	for _, alias := range pod.Spec.HostAliases {
		hosts = fmt.Appendf(hosts, "%s\t%s\n", alias.IP, strings.Join(alias.Hostnames, "\t"))
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(w.dir, "hosts"), hosts, 0o644)
	}
	resolv := "/etc/rlark/station/resolv.conf" // the site's resolver, when the node has joined one
	if _, statErr := os.Stat(resolv); statErr != nil {
		resolv = "/etc/resolv.conf"
	}
	binds := [][2]string{{filepath.Join(w.dir, "hosts"), "/etc/hosts"}, {resolv, "/etc/resolv.conf"}}
	for _, m := range c.VolumeMounts {
		source, mountErr := mountSource(w.mounts, m)
		err = errors.Join(err, mountErr)
		binds = append(binds, [2]string{source, m.MountPath})
	}
	if err != nil {
		return containerSpec{}, err
	}
	return containerSpec{Argv: command, Env: env, WorkingDir: cmp.Or(c.WorkingDir, img.Config.WorkingDir),
		UID: uint32(uid), GID: uint32(gid), Binds: binds}, nil
}

// prepareRoot copies the image into the container's root and creates its
// mount points.
func (w *podWorker) prepareRoot(img image, spec containerSpec, gpus bool) error {
	if err := w.p.images.copyRoot(img, spec.Root); err != nil {
		return err
	}
	if err := mountPoints(spec); err != nil || !gpus {
		return err
	}
	// As the NVIDIA container runtime's update-ldcache hook: the driver's
	// libraries bound in are in the root's linker cache, where programs
	// look libcuda up (Triton reads ldconfig -p). Run as root in the root;
	// an image without ldconfig has no cache to update.
	path, _ := inRoot(spec.Root, "/sbin/ldconfig")
	if _, err := os.Stat(path); path == "" || err != nil {
		return nil
	}
	line := argv(w.p.cfg, containerSpec{Root: spec.Root, Binds: spec.Binds, Log: spec.Log, Argv: []string{"/sbin/ldconfig"}})
	if out, err := exec.Command(line[0], line[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("ldconfig in the container: %w: %s", err, out)
	}
	return nil
}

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
			grace := time.Duration(ptr.Deref(probe.TerminationGracePeriodSeconds, ptr.Deref(pod.Spec.TerminationGracePeriodSeconds, 30))) * time.Second
			w.kill(pod, c, st, grace, fmt.Sprintf("Container %s failed %s probe, will be restarted", c.Name, strings.ToLower(kind)))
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
	port := func(p intstr.IntOrString) string {
		for _, named := range c.Ports {
			if p.Type == intstr.String && named.Name == p.StrVal {
				return strconv.Itoa(int(named.ContainerPort))
			}
		}
		return p.String()
	}
	switch {
	case h.Exec != nil:
		cmd := command(w.p.cfg, spec, h.Exec.Command)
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
	case h.HTTPGet != nil:
		get := h.HTTPGet
		url := fmt.Sprintf("%s://%s%s", strings.ToLower(string(cmp.Or(get.Scheme, corev1.URISchemeHTTP))),
			net.JoinHostPort(cmp.Or(get.Host, w.p.address), port(get.Port)), get.Path)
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
	case h.TCPSocket != nil:
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(cmp.Or(h.TCPSocket.Host, w.p.address), port(h.TCPSocket.Port)))
		if err != nil {
			return err
		}
		conn.Close()
	case h.Sleep != nil:
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(h.Sleep.Seconds) * time.Second):
		}
	}
	return nil
}

// imageUser is the uid and gid of an image's USER ("user[:group]"), each a
// number or a name in the image's /etc/passwd and /etc/group, as runc looks
// them up; a named user without a group runs in its passwd group.
func imageUser(root, spec string) (uid, gid int64, err error) {
	user, group, _ := strings.Cut(spec, ":")
	lookup := func(file, name string) ([]string, error) {
		path, err := inRoot(root, "/etc/"+file)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			if fields := strings.Split(line, ":"); len(fields) > 3 && fields[0] == name {
				return fields, nil
			}
		}
		return nil, fmt.Errorf("%s is not in the image's /etc/%s", name, file)
	}
	if uid, err = strconv.ParseInt(cmp.Or(user, "0"), 10, 32); err != nil {
		fields, lookupErr := lookup("passwd", user)
		if lookupErr != nil {
			return 0, 0, lookupErr
		}
		uid, err = strconv.ParseInt(fields[2], 10, 32)
		group = cmp.Or(group, fields[3])
	}
	if err != nil {
		return 0, 0, err
	}
	if gid, err = strconv.ParseInt(cmp.Or(group, "0"), 10, 32); err != nil {
		fields, lookupErr := lookup("group", group)
		if lookupErr != nil {
			return 0, 0, lookupErr
		}
		gid, err = strconv.ParseInt(fields[2], 10, 32)
	}
	return uid, gid, err
}
