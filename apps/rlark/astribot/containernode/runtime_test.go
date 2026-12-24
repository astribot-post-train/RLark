package containernode

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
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
