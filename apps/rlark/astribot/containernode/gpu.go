package containernode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// gpuDevice is a GPU's device file; N in /dev/nvidiaN is the GPU's index here.
var gpuDevice = regexp.MustCompile(`^nvidia([0-9]+)$`)

// deviceMinor is the line of /proc/driver/nvidia/gpus/<bus>/information that
// names the GPU's /dev/nvidiaN.
var deviceMinor = regexp.MustCompile(`(?m)^Device Minor:\s*([0-9]+)$`)

// gpus hands the machine's GPUs to containers. Without device cgroups, a
// container sees only its own GPUs because its /dev is a view that leaves the
// others out; the assignment lives in the state directory so a restarted agent
// gives a running container the same GPUs.
type gpus struct {
	cfg    Config
	dev    string   // the machine's /dev; a temporary directory in tests
	proc   string   // the machine's /proc/driver/nvidia/gpus; a temporary directory in tests
	file   string   // <state>/gpus.json
	driver []string // driver libraries and tools, bound into GPU containers at the same path
	all    []int

	mu      sync.Mutex
	held    map[string][]int // "<pod uid>/<container>" -> GPU indices
	keepers map[int]*keeper  // keepalive process per GPU
}

type keeper struct {
	held bool // runs Config.KeepaliveHeld
	cmd  *exec.Cmd
	done chan struct{}
}

func newGPUs(cfg Config) (*gpus, error) {
	ldconfig, err := exec.Command("ldconfig", "-p").Output()
	if err != nil {
		return nil, fmt.Errorf("ldconfig -p: %w", err)
	}
	g := &gpus{
		cfg:    cfg,
		dev:    "/dev",
		proc:   "/proc/driver/nvidia/gpus",
		file:   filepath.Join(cfg.StateDirectory, "gpus.json"),
		driver: driverFiles(ldconfig),
	}
	return g, g.load()
}

// driverFiles is what the NVIDIA container runtime would inject: the driver's
// user-space libraries (from the machine's linker cache) and its tools.
func driverFiles(ldconfig []byte) []string {
	tools := []string{"nvidia-smi", "nvidia-debugdump", "nvidia-persistenced", "nvidia-cuda-mps-control", "nvidia-cuda-mps-server"}
	var files []string
	for _, line := range strings.Split(string(ldconfig), "\n") {
		name, path, _ := strings.Cut(strings.TrimSpace(line), " => ")
		for _, prefix := range []string{"libcuda.", "libcudadebugger.", "libnvidia-", "libnvcuvid.", "libnvoptix."} {
			if strings.HasPrefix(name, prefix) {
				files = append(files, path)
			}
		}
	}
	// Every copy on PATH: a platform may put a wrapper first that runs the
	// driver's own tool by its path.
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		for _, tool := range tools {
			path := filepath.Join(dir, tool)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && !slices.Contains(files, path) {
				files = append(files, path)
			}
		}
	}
	return files
}

func (g *gpus) load() error {
	entries, err := os.ReadDir(g.dev)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if m := gpuDevice.FindStringSubmatch(entry.Name()); m != nil {
			index, _ := strconv.Atoi(m[1])
			g.all = append(g.all, index)
		}
	}
	slices.Sort(g.all)
	g.held, g.keepers = map[string][]int{}, map[int]*keeper{}
	data, err := os.ReadFile(g.file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, &g.held)
}

// free lists the GPUs no container holds; g.mu is held.
func (g *gpus) free() []int {
	return slices.DeleteFunc(slices.Clone(g.all), func(index int) bool {
		for _, held := range g.held {
			if slices.Contains(held, index) {
				return true
			}
		}
		return false
	})
}

// save writes the assignment atomically: a torn file after a crash would hand
// a running container's GPUs to another.
func (g *gpus) save() error {
	data, err := json.Marshal(g.held)
	if err != nil {
		return err
	}
	return nodefile.Replace(g.file, bytes.NewReader(data), 0o644)
}

// assign gives a container n GPUs and returns once no keepalive runs on them any
// more, or gives it the ones it already holds.
func (g *gpus) assign(pod types.UID, container string, n int) ([]int, error) {
	key := string(pod) + "/" + container
	g.mu.Lock()
	chosen, ok := g.held[key]
	if ok || n == 0 {
		g.mu.Unlock()
		return chosen, nil
	}
	free := g.free()
	if len(free) < n {
		g.mu.Unlock()
		return nil, fmt.Errorf("%s needs %d GPUs, %d are free", key, n, len(free))
	}
	chosen = free[:n]
	g.held[key] = chosen
	if err := g.save(); err != nil {
		delete(g.held, key)
		g.mu.Unlock()
		return nil, err
	}
	var keepers []*keeper
	for _, index := range chosen {
		if k := g.keepers[index]; k != nil {
			keepers = append(keepers, k)
		}
	}
	g.mu.Unlock()
	for _, k := range keepers {
		k.stop()
	}
	return chosen, nil
}

func (g *gpus) release(pod types.UID) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	maps.DeleteFunc(g.held, func(key string, _ []int) bool { return strings.HasPrefix(key, string(pod)+"/") })
	return g.save()
}

// holders lists the pods that hold GPUs.
func (g *gpus) holders() []types.UID {
	g.mu.Lock()
	defer g.mu.Unlock()
	var uids []types.UID
	for key := range g.held {
		uid, _, _ := strings.Cut(key, "/")
		uids = append(uids, types.UID(uid))
	}
	return uids
}

// keepalive keeps every GPU busy: the host platform takes back GPUs that stay
// idle.
func (g *gpus) keepalive(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		g.keepaliveRound()
		select {
		case <-ctx.Done():
			g.mu.Lock()
			keepers := slices.Collect(maps.Values(g.keepers))
			g.mu.Unlock()
			for _, k := range keepers {
				k.stop()
			}
			return nil
		case <-ticker.C:
		}
	}
}

// keepaliveRound starts Config.Keepalive on every free GPU without a keeper and
// Config.KeepaliveHeld on the others. A keeper of the wrong kind is stopped;
// like one that exited, it is replaced next round.
func (g *gpus) keepaliveRound() {
	g.mu.Lock()
	defer g.mu.Unlock()
	free := g.free()
	for _, index := range g.all {
		held := !slices.Contains(free, index)
		if k := g.keepers[index]; k == nil {
			g.startKeeper(index, held)
		} else if k.held != held {
			go k.stop()
		}
	}
}

// startKeeper starts the keepalive process, if one is configured, of one GPU;
// g.mu is held.
func (g *gpus) startKeeper(index int, held bool) {
	command := g.cfg.Keepalive
	if held {
		command = g.cfg.KeepaliveHeld
	}
	if len(command) == 0 {
		return
	}
	args := make([]string, len(command))
	for i, arg := range command {
		args[i] = strings.ReplaceAll(arg, "{gpu}", strconv.Itoa(index))
	}
	cmd := exec.Command(args[0], args[1:]...)
	// Its own process group so stop reaches its children; the marker lets
	// a restarted agent find and kill keepers it left behind.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), markerVariable+"=keepalive/"+strconv.Itoa(index))
	if err := cmd.Start(); err != nil {
		slog.Warn("start GPU keepalive", "gpu", index, "err", err)
		return
	}
	k := &keeper{held: held, cmd: cmd, done: make(chan struct{})}
	g.keepers[index] = k
	go func() {
		err := cmd.Wait()
		slog.Info("GPU keepalive exited", "gpu", index, "err", err)
		close(k.done)
		g.mu.Lock()
		delete(g.keepers, index)
		g.mu.Unlock()
	}()
}

func (k *keeper) stop() {
	_ = syscall.Kill(-k.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-k.done:
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(-k.cmd.Process.Pid, syscall.SIGKILL)
		<-k.done
	}
}

// binds builds devDir, the container's /dev: every entry of the machine's
// /dev except the GPUs not in indices, as placeholders for the binds of the
// real entries over them. GPU containers also get the driver files and a
// /proc/driver/nvidia/gpus with only their GPUs, which NVML (nvidia-smi)
// enumerates, as the NVIDIA container runtime gives them.
func (g *gpus) binds(indices []int, devDir string) ([][2]string, error) {
	procDir := devDir + "-gpus"
	for _, dir := range []string{devDir, procDir} {
		if err := os.RemoveAll(dir); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(devDir, 0o755); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(g.dev)
	if err != nil {
		return nil, err
	}
	var own []string
	for _, index := range indices {
		own = append(own, "nvidia"+strconv.Itoa(index))
	}
	binds := [][2]string{{devDir, "/dev"}}
	for _, entry := range entries {
		name := entry.Name()
		if gpuDevice.MatchString(name) && !slices.Contains(own, name) {
			continue
		}
		host := filepath.Join(g.dev, name)
		bind, err := devPlaceholder(entry, host, filepath.Join(devDir, name))
		if err != nil {
			return nil, err
		}
		if bind {
			binds = append(binds, [2]string{host, "/dev/" + name})
		}
	}
	if len(indices) == 0 {
		return binds, nil
	}
	for _, file := range g.driver {
		binds = append(binds, [2]string{file, file})
	}
	if err := os.MkdirAll(procDir, 0o755); err != nil {
		return nil, err
	}
	if err := g.copyGPUInformation(indices, procDir); err != nil {
		return nil, err
	}
	return append(binds, [2]string{procDir, "/proc/driver/nvidia/gpus"}), nil
}

// devPlaceholder creates the placeholder of one /dev entry, to be bound over
// with the host's entry when bind is true.
func devPlaceholder(entry fs.DirEntry, host, placeholder string) (bind bool, err error) {
	switch {
	case entry.Type()&fs.ModeSymlink != 0:
		// Links such as /dev/fd -> /proc/self/fd are copied, not bound:
		// they must resolve inside the container.
		target, err := os.Readlink(host)
		if err != nil {
			return false, err
		}
		return false, os.Symlink(target, placeholder)
	case entry.IsDir():
		return true, os.Mkdir(placeholder, 0o755)
	}
	return true, os.WriteFile(placeholder, nil, 0o644)
}

// copyGPUInformation copies the driver's description of the GPUs in indices
// into procDir. Copied, not bound: the entries are static, and their names
// (PCI addresses) hold colons, which proot's -b splits on.
func (g *gpus) copyGPUInformation(indices []int, procDir string) error {
	entries, err := os.ReadDir(g.proc)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		information, err := os.ReadFile(filepath.Join(g.proc, entry.Name(), "information"))
		if err != nil {
			return err
		}
		m := deviceMinor.FindSubmatch(information)
		if m == nil {
			continue
		}
		if index, _ := strconv.Atoi(string(m[1])); !slices.Contains(indices, index) {
			continue
		}
		if err := os.CopyFS(filepath.Join(procDir, entry.Name()), os.DirFS(filepath.Join(g.proc, entry.Name()))); err != nil {
			return err
		}
	}
	return nil
}
