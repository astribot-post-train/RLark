package containernode

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// A container's run: its process started from the image.

// startContainer creates and starts one run of c. A failed attempt leaves c
// waiting with the kubelet's reason and retries after the back-off.
func (w *podWorker) startContainer(pod *corev1.Pod, c *corev1.Container, st *container) {
	w.mu.Lock()
	st.state.Waiting = &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}
	run := st.restarts
	if st.ran {
		run++
	}
	w.mu.Unlock()

	// The image stays in the cache until the container has its copy.
	w.p.images.mu.RLock()
	defer w.p.images.mu.RUnlock()
	img, spec, reason, err := w.prepareRun(pod, c, st.backoff > 0, run)
	if err != nil {
		w.startFailed(pod, st, reason, err)
		return
	}
	cmd, err := start(w.p.cfg, spec)
	if err != nil {
		w.startFailed(pod, st, "RunContainerError", err)
		return
	}
	w.p.c.recorder.Eventf(pod, corev1.EventTypeNormal, "Started", "Started container %s", c.Name)

	startedAt := metav1.Now().Rfc3339Copy()
	id := fmt.Sprintf("proot://%s/%d", spec.Marker, run)
	exited := make(chan struct{})
	probes, stopProbes := context.WithCancel(context.Background())
	w.mu.Lock()
	st.state = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: startedAt}}
	st.restarts, st.ran = run, true
	st.id, st.imageID = id, img.Digest
	st.spec, st.proot, st.exited = spec, cmd.Process.Pid, exited
	w.mu.Unlock()
	go w.await(cmd, st, startedAt, id, exited, stopProbes)
	go w.probe(probes, pod, c, st, spec)
}

func (w *podWorker) startFailed(pod *corev1.Pod, st *container, reason string, err error) {
	w.mu.Lock()
	st.state = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: err.Error()}}
	st.backOff()
	w.mu.Unlock()
	w.p.c.recorder.Eventf(pod, corev1.EventTypeWarning, "Failed", "%s: %v", reason, err)
}

// prepareRun pulls c's image and makes everything run number run of it starts
// from. An error comes with the kubelet's reason for it.
func (w *podWorker) prepareRun(pod *corev1.Pod, c *corev1.Container, retried bool, run int32) (img image, spec containerSpec, reason string, err error) {
	recorder := w.p.c.recorder
	recorder.Eventf(pod, corev1.EventTypeNormal, "Pulling", "Pulling image %q", c.Image)
	if img, err = w.p.images.pull(w.start, pod, c.Image, c.ImagePullPolicy); err != nil {
		if retried {
			return img, spec, "ImagePullBackOff", err
		}
		return img, spec, "ErrImagePull", err
	}
	recorder.Eventf(pod, corev1.EventTypeNormal, "Pulled", "Pulled image %q (%s)", c.Image, img.Digest)

	gpuLimit := c.Resources.Limits["nvidia.com/gpu"]
	indices, err := w.p.gpus.assign(pod.UID, c.Name, int(gpuLimit.Value()))
	if err != nil {
		return img, spec, "CreateContainerError", err
	}
	dir := filepath.Join(w.dir, "containers", c.Name)
	gpuBinds, err := w.p.gpus.binds(indices, filepath.Join(dir, "dev"))
	if err != nil {
		return img, spec, "CreateContainerError", err
	}
	if spec, err = w.process(pod, c, img); err != nil {
		return img, spec, "CreateContainerConfigError", err
	}
	// The root at its own path too: /proc/self/maps, which proot does not
	// translate, names the loaded libraries by their paths here, and programs
	// open them again by those (vLLM finds libcudart so).
	spec.Root = filepath.Join(dir, "rootfs")
	spec.Binds = slices.Concat(gpuBinds, spec.Binds, [][2]string{{spec.Root, spec.Root}})
	spec.Marker = string(pod.UID) + "/" + c.Name
	spec.Log = filepath.Join(w.dir, "logs", c.Name, fmt.Sprintf("%d.log", run))
	removeOldLogs(filepath.Dir(spec.Log), run)
	if err := w.prepareRoot(img, spec, len(indices) > 0); err != nil {
		return img, spec, "CreateContainerError", err
	}
	recorder.Eventf(pod, corev1.EventTypeNormal, "Created", "Created container %s", c.Name)
	return img, spec, "", nil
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
		env = withoutRDMA(env, w.p.cfg.RDMA.SocketInterface)
	}
	uid, gid, err := runAs(pod, c, img)
	if err != nil {
		return containerSpec{}, err
	}
	binds, err := w.networkFiles(pod)
	if err != nil {
		return containerSpec{}, err
	}
	for _, m := range c.VolumeMounts {
		source, err := mountSource(w.mounts, m)
		if err != nil {
			return containerSpec{}, err
		}
		binds = append(binds, [2]string{source, m.MountPath})
	}
	return containerSpec{Argv: commandLine(c, img, vars), Env: env, WorkingDir: cmp.Or(c.WorkingDir, img.Config.WorkingDir),
		UID: uint32(uid), GID: uint32(gid), Binds: binds}, nil
}

// withoutRDMA is env for a container whose HCAs cannot be opened here: NCCL
// would fail on them, so it uses sockets on the interface the other nodes reach.
func withoutRDMA(env []string, socketInterface string) []string {
	env = slices.DeleteFunc(env, func(e string) bool {
		name, _, _ := strings.Cut(e, "=")
		return strings.HasPrefix(name, "NCCL_IB_") || slices.Contains([]string{"NCCL_NET", "NCCL_SOCKET_IFNAME", "GLOO_SOCKET_IFNAME"}, name)
	})
	return append(env, "NCCL_NET=Socket", "NCCL_SOCKET_IFNAME="+socketInterface, "GLOO_SOCKET_IFNAME="+socketInterface)
}

// commandLine is the image's command with what c puts in its place. Command and
// args see the variables env expansion sees, as with the kubelet.
func commandLine(c *corev1.Container, img image, vars map[string]string) []string {
	expandAll := func(in []string) []string {
		out := make([]string, len(in))
		for i, s := range in {
			out[i] = expand(s, vars)
		}
		return out
	}
	switch {
	case len(c.Command) > 0:
		return slices.Concat(expandAll(c.Command), expandAll(c.Args))
	case len(c.Args) > 0:
		return slices.Concat(img.Config.Entrypoint, expandAll(c.Args))
	}
	return slices.Concat(img.Config.Entrypoint, img.Config.Cmd)
}

// runAs is the user c runs as: the image's, unless the pod or, before it, c names one.
func runAs(pod *corev1.Pod, c *corev1.Container, img image) (uid, gid int64, err error) {
	uid, gid, err = imageUser(img.Root, img.Config.User)
	if err != nil {
		return 0, 0, fmt.Errorf("image user %q: %w", img.Config.User, err)
	}
	uid = ptr.Deref(pod.Spec.SecurityContext.RunAsUser, uid)
	gid = ptr.Deref(pod.Spec.SecurityContext.RunAsGroup, gid)
	if c.SecurityContext != nil {
		uid = ptr.Deref(c.SecurityContext.RunAsUser, uid)
		gid = ptr.Deref(c.SecurityContext.RunAsGroup, gid)
	}
	return uid, gid, nil
}

// networkFiles writes the pod's hosts file and binds it and the resolver's
// configuration: every pod shares the machine's network.
func (w *podWorker) networkFiles(pod *corev1.Pod) ([][2]string, error) {
	hosts, err := os.ReadFile("/etc/hosts")
	if err != nil {
		return nil, err
	}
	for _, alias := range pod.Spec.HostAliases {
		hosts = fmt.Appendf(hosts, "%s\t%s\n", alias.IP, strings.Join(alias.Hostnames, "\t"))
	}
	hostsFile := filepath.Join(w.dir, "hosts")
	if err := os.WriteFile(hostsFile, hosts, 0o644); err != nil {
		return nil, err
	}
	resolv := "/etc/rlark/station/resolv.conf" // the site's resolver, when the node has joined one
	if _, err := os.Stat(resolv); err != nil {
		resolv = "/etc/resolv.conf"
	}
	return [][2]string{{hostsFile, "/etc/hosts"}, {resolv, "/etc/resolv.conf"}}, nil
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
