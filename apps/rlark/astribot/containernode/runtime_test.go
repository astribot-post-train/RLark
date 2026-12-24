package containernode

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// fakeProot drops proot's options and runs the command on the host as its child, so the
// runtime's process and log handling is tested without proot. Like proot it waits for what
// the command leaves behind, unless --kill-on-exit is given: every process of the command
// holds the write end of a FIFO, which the script reads to its end.
func fakeProot(t *testing.T) Config {
	path := filepath.Join(t.TempDir(), "proot")
	script := `#!/bin/sh
while [ $# -gt 0 ]; do case "$1" in -r|-w|-b) shift 2;; --kill-on-exit) ends=1; shift;; *) break;; esac; done
left="$0.$$"
mkfifo "$left"
exec 3<&0
"$@" <&3 3<&- 9>"$left" &
exec 8<"$left"
rm "$left"
wait $!
status=$?
[ "$ends" ] || cat <&8
exit $status
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Config{Proot: path}
}

func testSpec(t *testing.T, script string) containerSpec {
	dir := t.TempDir()
	return containerSpec{Marker: "uid-" + strconv.Itoa(os.Getpid()) + "/" + t.Name(), Root: filepath.Join(dir, "rootfs"),
		Argv: []string{"sh", "-c", script}, Env: []string{"PATH=" + os.Getenv("PATH")},
		UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Log: filepath.Join(dir, "logs", "main", "0.log")}
}

// waitLogged waits until both output FIFOs are drained into the log.
func waitLogged(t *testing.T, s containerSpec) {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		_, stdoutErr := os.Stat(s.Log + ".stdout")
		_, stderrErr := os.Stat(s.Log + ".stderr")
		if os.IsNotExist(stdoutErr) && os.IsNotExist(stderrErr) {
			return
		}
	}
	t.Fatal("log copy did not finish")
}

func TestArgv(t *testing.T) {
	s := containerSpec{Root: "/w/rootfs", Argv: []string{"python", "-m", "x"}, WorkingDir: "/fleet", Log: "/w/0.log",
		Binds: [][2]string{{"/w/dev", "/dev"}, {"/dev/null", "/dev/null"}}}
	want := []string{"proot", "-r", "/w/rootfs", "-w", "/fleet", "-b", "/proc", "-b", "/sys",
		"-b", "/w/dev:/dev", "-b", "/dev/null:/dev/null",
		"-b", "/w/0.log.stdout:/proc/1/fd/1", "-b", "/w/0.log.stderr:/proc/1/fd/2", "python", "-m", "x"}
	if got := argv(Config{Proot: "proot"}, s); !slices.Equal(got, want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
	s.WorkingDir = ""
	if got := argv(Config{Proot: "proot"}, s); got[4] != "/" {
		t.Fatalf("default working directory = %q, want /", got[4])
	}
}

func TestStartWritesCRILog(t *testing.T) {
	s := testSpec(t, `echo "marker=$RLARK_CONTAINER_NODE_ID"; echo oops >&2; head -c 20000 /dev/zero | tr '\0' a; echo; sleep 0.3`)
	cmd, err := start(fakeProot(t), s)
	if err != nil {
		t.Fatal(err)
	}
	// A preStop hook writing ">> /proc/1/fd/1" opens the bound FIFO.
	hook, err := os.OpenFile(s.Log+".stdout", os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	hook.WriteString("from hook\n")
	hook.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	waitLogged(t, s)

	data, _ := os.ReadFile(s.Log)
	var records []string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		fields := strings.SplitN(line, " ", 4)
		if _, err := time.Parse(time.RFC3339Nano, fields[0]); err != nil {
			t.Fatalf("record %q: %v", line, err)
		}
		records = append(records, fields[1]+" "+fields[2]+" "+strconv.Itoa(len(fields[3])))
	}
	for _, want := range []string{"stdout F " + strconv.Itoa(len("marker="+s.Marker)), "stderr F 4", "stdout P 16384", "stdout F 3616", "stdout F 9"} {
		if !slices.Contains(records, want) {
			t.Errorf("records %q lack %q", records, want)
		}
	}

	var out bytes.Buffer
	if err := readLog(s.Log, corev1.PodLogOptions{}, &out, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"marker=" + s.Marker + "\n", "oops\n", "from hook\n", strings.Repeat("a", 20000) + "\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("log lacks %.40q", want)
		}
	}
}

// alive reports whether pid runs (a zombie does not).
func alive(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return err == nil && !strings.Contains(string(stat), ") Z ")
}

func TestStopEscalatesAndReachesTheGroup(t *testing.T) {
	// The child drops its environment, so only the group reaches it; the
	// shell ignores SIGTERM, so only SIGKILL after the grace period ends it.
	s := testSpec(t, `env -i sleep 1000 & echo $!; trap "" TERM; while :; do sleep 0.05; done`)
	cmd, err := start(fakeProot(t), s)
	if err != nil {
		t.Fatal(err)
	}
	var child int
	for deadline := time.Now().Add(5 * time.Second); child == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var out bytes.Buffer
		readLog(s.Log, corev1.PodLogOptions{}, &out, nil)
		child, _ = strconv.Atoi(strings.TrimSpace(out.String()))
	}
	began := time.Now()
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	stop(s.Marker, cmd.Process.Pid, exited, 300*time.Millisecond)
	if took := time.Since(began); took < 300*time.Millisecond {
		t.Fatalf("stop returned after %v, before the grace period", took)
	}
	<-exited
	if status := cmd.ProcessState.Sys().(syscall.WaitStatus); !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("container ended with %v, want SIGKILL", cmd.ProcessState)
	}
	for deadline := time.Now().Add(2 * time.Second); alive(child); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("child %d outlived stop", child)
		}
	}
}

func TestStopReturnsWhenTheContainerExits(t *testing.T) {
	// Only the main process is asked to end, as in a runtime: its child says so if it is as well.
	s := testSpec(t, `sh -c 'trap "echo child asked" TERM; while :; do sleep 0.05; done' & trap "echo main asked; exit 0" TERM; echo up; while :; do sleep 0.05; done`)
	cmd, err := start(fakeProot(t), s)
	if err != nil {
		t.Fatal(err)
	}
	logged := func() string {
		var out bytes.Buffer
		readLog(s.Log, corev1.PodLogOptions{}, &out, nil)
		return out.String()
	}
	for deadline := time.Now().Add(5 * time.Second); logged() == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	began := time.Now()
	stop(s.Marker, cmd.Process.Pid, exited, time.Minute)
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("stop took %v for a container that exits on SIGTERM", took)
	}
	waitLogged(t, s)
	if logged() != "up\nmain asked\n" {
		t.Fatalf("the container said %q", logged())
	}
}

func TestKillLeftovers(t *testing.T) {
	cmd := exec.Command("sleep", "1000")
	cmd.Env = []string{markerVariable + "=earlier/main"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() { done <- cmd.Wait() }()
	go killLeftovers(t.Context())
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("leftover was not killed")
	}
}

func TestReadLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "0.log")
	base := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	at := func(seconds int) string {
		return base.Add(time.Duration(seconds) * time.Second).Format(time.RFC3339Nano)
	}
	os.WriteFile(path, []byte(at(0)+" stdout F one\n"+at(1)+" stderr F two\n"+at(2)+" stdout P thr\n"+at(2)+" stdout F ee\n"+at(3)+" stdout F four\n"), 0o644)
	for _, test := range []struct {
		name string
		opts corev1.PodLogOptions
		want string
	}{
		{"all", corev1.PodLogOptions{}, "one\ntwo\nthree\nfour\n"},
		{"tail", corev1.PodLogOptions{TailLines: ptr.To[int64](2)}, "ee\nfour\n"},
		{"tail longer than the log", corev1.PodLogOptions{TailLines: ptr.To[int64](10)}, "one\ntwo\nthree\nfour\n"},
		{"tail zero", corev1.PodLogOptions{TailLines: ptr.To[int64](0)}, ""},
		{"since", corev1.PodLogOptions{SinceTime: &metav1.Time{Time: base.Add(2 * time.Second)}}, "three\nfour\n"},
		{"limit", corev1.PodLogOptions{LimitBytes: ptr.To[int64](6)}, "one\ntw"},
		{"timestamps", corev1.PodLogOptions{TailLines: ptr.To[int64](1), Timestamps: true}, at(3) + " four\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := readLog(path, test.opts, &out, nil); err != nil {
				t.Fatal(err)
			}
			if out.String() != test.want {
				t.Fatalf("got %q, want %q", out.String(), test.want)
			}
		})
	}

	t.Run("follow reads what comes before the end", func(t *testing.T) {
		calls := 0
		follow := func() bool {
			// The container writes its last line and exits.
			if calls++; calls == 2 {
				log, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
				log.WriteString(at(4) + " stdout F five\n")
				log.Close()
				return false
			}
			return true
		}
		var out bytes.Buffer
		if err := readLog(path, corev1.PodLogOptions{Follow: true, TailLines: ptr.To[int64](1)}, &out, follow); err != nil {
			t.Fatal(err)
		}
		if out.String() != "four\nfive\n" {
			t.Fatalf("got %q", out.String())
		}
	})
}

func TestARunsLogIsRotatedUnderItsReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "3.log")
	file, err := openLog(path)
	if err != nil {
		t.Fatal(err)
	}
	log := &runLog{path: path, file: file}
	record := func(text string) []byte {
		return []byte(time.Now().Format(time.RFC3339Nano) + " stdout F " + text + "\n")
	}
	log.write(record("one"))
	calls := 0
	follow := func() bool {
		if calls++; calls == 1 {
			log.write(record("two"))
			log.size = logLimit
			log.write(record("three"))
		}
		return calls < 3
	}
	var out bytes.Buffer
	if err := readLog(path, corev1.PodLogOptions{Follow: true}, &out, follow); err != nil {
		t.Fatal(err)
	}
	if out.String() != "one\ntwo\nthree\n" {
		t.Fatalf("followed %q", out.String())
	}
	if old, err := os.ReadFile(path + ".1"); err != nil || strings.Count(string(old), "\n") != 2 {
		t.Fatalf("rotated log %q, %v", old, err)
	}
	log.file.Close()

	for _, name := range []string{"1.log", "1.log.1", "2.log", "2.log.1"} {
		os.WriteFile(filepath.Join(filepath.Dir(path), name), nil, 0o644)
	}
	removeOldLogs(filepath.Dir(path), 3)
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*"))
	for i := range left {
		left[i] = filepath.Base(left[i])
	}
	if !slices.Equal(left, []string{"2.log", "2.log.1", "3.log", "3.log.1"}) {
		t.Fatalf("logs left: %q", left)
	}
}

func TestMountPointsAreMadeInsideTheRoot(t *testing.T) {
	dir := t.TempDir()
	root, hostDir, hostFile := filepath.Join(dir, "root"), filepath.Join(dir, "data"), filepath.Join(dir, "token")
	for _, d := range []string{filepath.Join(root, "mnt"), hostDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(hostFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An image's absolute symlink must not lead the directories out of the root.
	if err := os.Symlink(dir, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	s := containerSpec{Root: root, Binds: [][2]string{{hostDir, "/mnt/ks3/post_train"}, {hostFile, "/var/lib/fleet/site_token"},
		{hostDir, "/dev/shm/fleet_data"}}}
	if err := mountPoints(s); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "mnt/ks3/post_train")); err != nil || !info.IsDir() {
		t.Fatalf("directory mount point: %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, "var/lib/fleet/site_token")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("file mount point: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "dev")); !os.IsNotExist(err) {
		t.Fatalf("a mount point under /dev was made: %v", err)
	}
	if err := os.Symlink("/run", filepath.Join(root, "var/run")); err != nil {
		t.Fatal(err)
	}
	s.Binds = [][2]string{{hostDir, "/escape/outside"}, {hostDir, "/var/run/secrets/token"}}
	if err := mountPoints(s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "outside")); !os.IsNotExist(err) {
		t.Fatalf("made outside the root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, dir, "outside")); err != nil {
		t.Fatalf("an absolute link's target is not the root's: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "run/secrets/token")); err != nil {
		t.Fatalf("/var/run -> /run not followed in the root: %v", err)
	}
}

// A container's proot names its root on its command line, which anyone can
// read: its processes are found also when their environment cannot be.
func TestProcessesFindsAContainersProotByItsRoot(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "sleep 30; :", "-r", "/w/pods/uid-1/containers/main/rootfs")
	cmd.Args[0] = "proot"
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Contains(processes(func(m string) bool { return m == "uid-1/main" }), cmd.Process.Pid) {
		if time.Now().After(deadline) {
			t.Fatal("the proot of uid-1/main is not listed")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestLocalProotIsExecutableByAnyUser(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	cfg := fakeProot(t)
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(cfg.Proot, filepath.Join(state, "proot")); err != nil {
		t.Fatal(err)
	}
	cfg.Proot, cfg.WorkDirectory = filepath.Join(state, "proot"), t.TempDir()
	for range 2 { // again over the copy of an earlier start
		local, err := localProot(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(local); err != nil || info.Mode().Perm() != 0o755 || filepath.Dir(local) != cfg.WorkDirectory {
			t.Fatalf("copy %s: %v %v", local, info, err)
		}
		if out, err := exec.Command(local, "-r", "/", "echo", "ok").Output(); err != nil || string(out) != "ok\n" {
			t.Fatalf("copy runs: %q %v", out, err)
		}
	}
}
