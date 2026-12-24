package containernode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
)

// testGPUs is a machine whose /dev holds the given GPUs and a few other entries.
func testGPUs(t *testing.T, cfg Config, count int) *gpus {
	t.Helper()
	dir := t.TempDir()
	dev := filepath.Join(dir, "dev")
	for _, path := range []string{"dev/shm", "dev/infiniband"} {
		if err := os.MkdirAll(filepath.Join(dir, path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	names := []string{"null", "nvidiactl", "nvidia-uvm"}
	for i := range count {
		names = append(names, "nvidia"+string(rune('0'+i)))
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dev, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/proc/self/fd", filepath.Join(dev, "fd")); err != nil {
		t.Fatal(err)
	}
	proc := filepath.Join(dir, "proc-gpus")
	for i := range count {
		bus := filepath.Join(proc, fmt.Sprintf("0000:%02x:00.0", 0x10+i))
		if err := os.MkdirAll(bus, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bus, "information"), fmt.Appendf(nil, "Model: H100\nDevice Minor: %d\n", i), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := &gpus{cfg: cfg, dev: dev, proc: proc, file: filepath.Join(dir, "gpus.json"), driver: []string{"/usr/lib/libcuda.so.1"}}
	if err := g.load(); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGPUAssignmentIsIdempotentPersistedAndReleased(t *testing.T) {
	g := testGPUs(t, Config{}, 4)
	if g.count() != 4 {
		t.Fatalf("count = %d", g.count())
	}
	first, err := g.assign("pod-a", "main", 2)
	if err != nil || !slices.Equal(first, []int{0, 1}) {
		t.Fatalf("assign = %v, %v", first, err)
	}
	again, _ := g.assign("pod-a", "main", 2)
	if !slices.Equal(again, first) {
		t.Fatalf("second assign = %v, want %v", again, first)
	}
	if none, err := g.assign("pod-a", "sidecar", 0); err != nil || none != nil {
		t.Fatalf("assign 0 = %v, %v", none, err)
	}
	if _, err := g.assign("pod-b", "main", 3); err == nil {
		t.Fatal("3 GPUs assigned with 2 free")
	}

	// A restarted agent reads the same assignment back.
	restarted := &gpus{dev: g.dev, file: g.file}
	if err := restarted.load(); err != nil {
		t.Fatal(err)
	}
	other, err := restarted.assign("pod-b", "engine", 2)
	if err != nil || !slices.Equal(other, []int{2, 3}) {
		t.Fatalf("assign after restart = %v, %v", other, err)
	}
	holders := restarted.holders()
	slices.Sort(holders)
	if !slices.Equal(holders, []types.UID{"pod-a", "pod-b"}) {
		t.Fatalf("holders = %v", holders)
	}
	if err := restarted.release("pod-a"); err != nil {
		t.Fatal(err)
	}
	if free := restarted.free(); !slices.Equal(free, []int{0, 1}) {
		t.Fatalf("free after release = %v", free)
	}
}

func TestDevViewHidesOtherGPUs(t *testing.T) {
	g := testGPUs(t, Config{}, 3)
	devDir := filepath.Join(t.TempDir(), "dev")
	binds, err := g.binds([]int{1}, devDir)
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{devDir, "/dev"}}
	for _, name := range []string{"infiniband", "null", "nvidia-uvm", "nvidia1", "nvidiactl", "shm"} {
		want = append(want, [2]string{filepath.Join(g.dev, name), "/dev/" + name})
	}
	want = append(want, [2]string{"/usr/lib/libcuda.so.1", "/usr/lib/libcuda.so.1"},
		[2]string{devDir + "-gpus", "/proc/driver/nvidia/gpus"})
	if !slices.Equal(binds, want) {
		t.Fatalf("binds = %v\nwant %v", binds, want)
	}
	if target, err := os.Readlink(filepath.Join(devDir, "fd")); err != nil || target != "/proc/self/fd" {
		t.Fatalf("fd link = %q, %v", target, err)
	}
	listed, _ := os.ReadDir(devDir + "-gpus")
	if len(listed) != 1 || listed[0].Name() != "0000:11:00.0" {
		t.Fatalf("/proc GPU list = %v, want only GPU 1's", listed)
	}
	if info, err := os.ReadFile(filepath.Join(devDir+"-gpus", "0000:11:00.0", "information")); !strings.Contains(string(info), "Device Minor: 1") {
		t.Fatalf("GPU 1's information = %q, %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(devDir, "shm")); err != nil || !info.IsDir() {
		t.Fatalf("shm placeholder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(devDir, "nvidia0")); !os.IsNotExist(err) {
		t.Fatalf("nvidia0 placeholder exists: %v", err)
	}

	// Without GPUs: no GPU device and no driver files; a rebuilt view drops
	// what an earlier one had.
	binds, err = g.binds(nil, devDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, bind := range binds {
		if gpuDevice.MatchString(filepath.Base(bind[0])) || bind[1] == "/usr/lib/libcuda.so.1" {
			t.Fatalf("GPU-less view binds %v", bind)
		}
	}
	if _, err := os.Stat(filepath.Join(devDir, "nvidia1")); !os.IsNotExist(err) {
		t.Fatalf("nvidia1 placeholder kept: %v", err)
	}
	if _, err := os.Stat(devDir + "-gpus"); !os.IsNotExist(err) {
		t.Fatalf("GPU-less view keeps a /proc GPU list: %v", err)
	}
}

func TestDriverFilesFromLinkerCache(t *testing.T) {
	ldconfig := []byte(`1234 libs found in cache ` + "`/etc/ld.so.cache'" + `
	libnvidia-ml.so.1 (libc6,x86-64) => /lib/x86_64-linux-gnu/libnvidia-ml.so.1
	libcudart.so.12 (libc6,x86-64) => /usr/local/cuda/lib64/libcudart.so.12
	libcuda.so.1 (libc6,x86-64) => /lib/x86_64-linux-gnu/libcuda.so.1
	libc.so.6 (libc6,x86-64) => /lib/x86_64-linux-gnu/libc.so.6
`)
	files := driverFiles(ldconfig)
	if !slices.Equal(files[:2], []string{"/lib/x86_64-linux-gnu/libnvidia-ml.so.1", "/lib/x86_64-linux-gnu/libcuda.so.1"}) {
		t.Fatalf("driver files = %v", files)
	}
	for _, file := range files[2:] {
		if filepath.Base(file) == "libcudart.so.12" || filepath.Base(file) == "libc.so.6" {
			t.Fatalf("not a driver file: %s", file)
		}
	}
}

func TestKeepaliveFollowsWhetherAContainerHoldsTheGPU(t *testing.T) {
	out := t.TempDir()
	command := func(name string) []string {
		return []string{"sh", "-c", "touch " + out + "/" + name + "{gpu}; exec sleep 600"}
	}
	g := testGPUs(t, Config{Keepalive: command("free"), KeepaliveHeld: command("held")}, 2)
	if _, err := g.assign("pod", "main", 1); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- g.keepalive(ctx) }()
	for _, name := range []string{"held0", "free1"} {
		waitFor(t, func() bool { _, err := os.Stat(filepath.Join(out, name)); return err == nil })
	}
	g.mu.Lock()
	held := g.keepers[0]
	g.mu.Unlock()

	// A container that starts again on its GPUs leaves the keeper there.
	if _, err := g.assign("pod", "main", 1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held.done:
		t.Fatal("keeper of the held GPU stopped")
	default:
	}

	if err := g.release("pod"); err != nil {
		t.Fatal(err)
	}
	g.keepaliveRound()
	<-held.done
	waitFor(t, func() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.keepers[0] == nil })
	g.keepaliveRound()
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(out, "free0")); return err == nil })

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestKeepaliveRunsOnFreeGPUsAndYieldsToAssignment(t *testing.T) {
	out := t.TempDir()
	g := testGPUs(t, Config{Keepalive: []string{"sh", "-c", "echo $$ > " + out + "/{gpu}; exec sleep 600"}}, 2)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- g.keepalive(ctx) }()

	for _, gpu := range []string{"0", "1"} {
		waitFor(t, func() bool { _, err := os.Stat(filepath.Join(out, gpu)); return err == nil })
	}
	g.mu.Lock()
	taken, kept := g.keepers[0], g.keepers[1]
	g.mu.Unlock()
	if _, err := g.assign("pod", "main", 1); err != nil {
		t.Fatal(err)
	}
	// assign returns only after the keeper on its GPU has exited.
	select {
	case <-taken.done:
	default:
		t.Fatal("keeper of the assigned GPU still runs")
	}
	select {
	case <-kept.done:
		t.Fatal("keeper of the free GPU stopped")
	default:
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	<-kept.done
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
	}
}
