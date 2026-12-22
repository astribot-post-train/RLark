package addons

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
)

// nvidia-driver: one privileged Pod on each chosen node, in the node's network and PIDs, with the declared driver and
// fabric manager, a long grace period for an installation in progress, and a script the shell accepts.
func TestNvidiaDriverRenders(t *testing.T) {
	values := map[string]string{"image": "registry/rlark/busybox@sha256:1", "nodeSelector": "rlark.io/nvidia-driver=true",
		"version": "615.71.10", "runUrl": "https://example/NVIDIA-Linux-x86_64-615.71.10.run", "runSha256": "a",
		"fabricManagerUrl": "https://example/fm.deb", "fabricManagerSha256": "b", "kernelModuleType": "open", "proxy": "http://proxy:6666", "hostServices": "elfin-epc"}
	var daemonSet *appsv1.DaemonSet
	for _, object := range render(t, "nvidia-driver", values) {
		daemonSet = object.(*appsv1.DaemonSet)
	}
	pod := daemonSet.Spec.Template.Spec
	driver := pod.Containers[0]
	env := map[string]string{}
	for _, variable := range driver.Env {
		env[variable.Name] = variable.Value
	}
	if !pod.HostNetwork || !pod.HostPID || pod.NodeSelector["rlark.io/nvidia-driver"] != "true" || !*driver.SecurityContext.Privileged ||
		*pod.TerminationGracePeriodSeconds != 900 || env["VERSION"] != "615.71.10" || env["FM_SHA256"] != "b" || env["PROXY"] != "http://proxy:6666" || env["HOST_SERVICES"] != "elfin-epc" {
		t.Fatalf("nvidia-driver %+v", pod)
	}
	if out, err := exec.Command("sh", "-n", "-c", driver.Args[0]).CombinedOutput(); err != nil {
		t.Fatalf("the script: %v %s", err, out)
	}
}

// driverCase is a node before a pass of nvidia-driver and what the pass has to do to it.
type driverCase struct {
	loaded, fabricManager string // the node's versions before
	proprietary           bool   // the module loaded before, where the declared one is open
	gpuUnit               string // the cgroup of the process with a GPU open, "" when there is none
	run, dpkg, fabric     string
	uncached              bool   // the packages are still to be downloaded
	want, not             string // in the log of the Pod and of the commands the node got
	after                 string // the driver loaded in the end
	ready                 bool
}

// nvidia-driver's loop against a fake node: it never switches under a process with a GPU open, a failed switch leaves the
// node's services running and is not taken for done, and Ready needs the fabric manager and every GPU's fabric.
func TestNvidiaDriverSwitches(t *testing.T) {
	run := "echo $VERSION > $NODE/installed"
	completed := "    Fabric\n        State       : Completed\n"
	started := "systemctl start nvidia-persistenced nvidia-fabricmanager elfin-epc ksc-monitor-daemon"
	for name, test := range map[string]driverCase{
		"a GPU in use":              {loaded: "1.0", gpuUnit: "/kubepods.slice/x", run: run, want: "waits: GPU in use by 100:python", not: "systemctl", after: "1.0"},
		"a host service holds it":   {loaded: "1.0", gpuUnit: "/system.slice/ksc-monitor-daemon.service", run: run, want: "driver 2.0 open loaded", after: "2.0"},
		"the installer fails":       {loaded: "1.0", run: "exit 1", want: started, not: "driver 1.0 open loaded", after: "1.0"},
		"the fabric manager fails":  {loaded: "1.0", run: run, dpkg: "[ $1 != -i ] || exit 1", want: started, not: "driver 2.0 open loaded", after: "2.0"},
		"no fabric manager yet":     {loaded: "2.0", run: run, want: "driver 2.0 open loaded", after: "2.0"},
		"one GPU's fabric not done": {loaded: "2.0", fabricManager: "2.0-1", fabric: completed + strings.Replace(completed, "Completed", "In Progress", 1), want: "fabric is not Completed", not: "systemctl", after: "2.0"},
		"all done":                  {loaded: "2.0", fabricManager: "2.0-1", fabric: completed + completed, not: "systemctl", after: "2.0", ready: true},
		"another module type":       {loaded: "2.0", fabricManager: "2.0-1", proprietary: true, run: run, want: "driver 2.0 proprietary -> 2.0 open: installing", after: "2.0"},
		"module type, GPU in use":   {loaded: "2.0", fabricManager: "2.0-1", proprietary: true, gpuUnit: "/kubepods.slice/x", run: run, want: "waits: GPU in use by 100:python", not: "systemctl", after: "2.0"},
		"the first download":        {loaded: "1.0", run: run, uncached: true, want: "driver 2.0 open loaded", not: ".run: ", after: "2.0"},
		"replaced while installing": {loaded: "1.0", run: run + "; kill -TERM $(cat $NODE/pid)", want: "driver 2.0 open loaded", not: "next pass", after: "2.0"},
	} {
		t.Run(name, func(t *testing.T) {
			node := fakeDriverNode(t, test)
			output := runDriverPass(t, node, test)
			version, _ := os.ReadFile(filepath.Join(node, "proc/driver/nvidia/version"))
			_, notReady := os.Stat(filepath.Join(node, "ready"))
			_, unblocked := os.Stat(filepath.Join(node, "modprobe.d/rlark-nvidia-switch.conf"))
			if !strings.Contains(output, test.want) || test.not != "" && strings.Contains(output, test.not) ||
				!strings.Contains(string(version), " "+test.after+" ") || test.ready != (notReady == nil) || unblocked == nil {
				t.Fatalf("driver %q, not ready: %v, modprobe unblocked: %v, log:\n%s", version, notReady, unblocked, output)
			}
		})
	}
}

// A download the proxy cuts off for good is kept for the next pass to resume; one the server refuses to resume is not.
func TestNvidiaDriverKeepsPartialDownload(t *testing.T) {
	for curlStatus, kept := range map[string]bool{"7": true, "22": false, "33": false} {
		test := driverCase{loaded: "1.0", uncached: true}
		node := fakeDriverNode(t, test)
		curl := "#!/bin/sh\nwhile [ $1 != -o ]; do shift; done; echo half > $2; exit " + curlStatus + "\n"
		if err := os.WriteFile(filepath.Join(node, "bin/curl"), []byte(curl), 0o755); err != nil {
			t.Fatal(err)
		}
		output := runDriverPass(t, node, test)
		_, missing := os.Stat(filepath.Join(node, "cache/rlark-nvidia-driver/NVIDIA-Linux-x86_64-2.0.run.part"))
		if kept != (missing == nil) || !strings.Contains(output, "download of 2.0 failed") {
			t.Errorf("curl exits %s: partial download %v, log:\n%s", curlStatus, missing, output)
		}
	}
}

// fakeDriverNode lays out the files of a node and the commands the script runs on it, and returns the directory.
func fakeDriverNode(t *testing.T, test driverCase) string {
	t.Helper()
	node := t.TempDir()
	files := map[string]string{
		"ready":                                 "", // from before the module changed
		"modprobe.d/rlark-nvidia-switch.conf":   "", // from a Pod killed in a switch
		"installed":                             test.loaded,
		"proc/driver/nvidia/version":            "NVRM version: NVIDIA UNIX Open Kernel Module  " + test.loaded + "  Release\n",
		"proc/modules":                          "nvidia 1 0\n",
		"proc/driver/nvidia-nvswitch/devices/0": "",
		"fabric":                                test.fabric,
		"fabric-manager":                        test.fabricManager,
		"remote/run":                            test.run,
		"remote/deb":                            "deb",
		"proc/100/comm":                         "python\n",
		"proc/100/cgroup":                       "0::/init.scope\n",
		"proc/200/comm":                         "bash\n", // the last process never has a GPU open
		"proc/200/cgroup":                       "0::/init.scope\n",
	}
	for command, body := range map[string]string{
		"nsenter":    "while [ \"$1\" != -- ]; do shift; done; shift; exec \"$@\"",
		"systemctl":  "echo systemctl $*",
		"nvidia-smi": "cat $NODE/fabric",
		"curl":       "while [ $1 != -o ]; do shift; done; cp $NODE/remote/$3 $2",
		"modinfo":    "exit 1",
		"rmmod":      "sed -i \"/^$1 /d\" $NODE/proc/modules; [ $1 != nvidia ] || rm $NODE/proc/driver/nvidia/version",
		"modprobe":   "[ -f $NODE/modprobe.d/* ] && exit 1; echo \"NVRM version: NVIDIA UNIX Open Kernel Module  $(cat $NODE/installed)  Release\" > $NODE/proc/driver/nvidia/version",
		"dpkg":       "echo dpkg $*; " + test.dpkg + "\n[ $1 = -l ] || echo 2.0-1 > $NODE/fabric-manager",
		"dpkg-query": "echo \"install ok installed $(cat $NODE/fabric-manager)\"",
	} {
		files["bin/"+command] = "#!/bin/sh\n" + body + "\n"
	}
	if !test.uncached {
		files["cache/rlark-nvidia-driver/NVIDIA-Linux-x86_64-2.0.run"] = test.run
		files["cache/rlark-nvidia-driver/fabricmanager-2.0.deb"] = "deb"
	}
	if test.proprietary {
		files["proc/driver/nvidia/version"] = "NVRM version: NVIDIA UNIX x86_64 Kernel Module  " + test.loaded + "  Release\n"
	}
	if test.gpuUnit != "" {
		files["proc/100/cgroup"] = "0::" + test.gpuUnit + "\n"
	}
	for path, content := range files {
		file := filepath.Join(node, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, process := range []string{"100", "200"} {
		os.Mkdir(filepath.Join(node, "proc", process, "fd"), 0o755)
	}
	if test.gpuUnit != "" {
		os.Symlink("/dev/nvidia0", filepath.Join(node, "proc/100/fd/3"))
	}
	return node
}

// runDriverPass runs one pass of the rendered script with the node's directory in place of the node, and returns its log.
func runDriverPass(t *testing.T, node string, test driverCase) string {
	t.Helper()
	objects := render(t, "nvidia-driver", map[string]string{"image": "busybox", "version": "2.0", "runUrl": "run", "runSha256": "x"})
	script := objects[0].(*appsv1.DaemonSet).Spec.Template.Spec.Containers[0].Args[0]
	script = strings.NewReplacer("/proc/", node+"/proc/", "/run/modprobe.d", node+"/modprobe.d", "/var/cache", node+"/cache", "/tmp/ready", node+"/ready",
		"sleep 10 & wait $!", ":", "sleep 60 & wait $!", "echo next pass; exit", "sleep 3600 & wait $!", "exit").Replace(script)
	digest := func(content string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(content))) }
	command := exec.Command("sh", "-c", "echo $$ > $NODE/pid\n"+script)
	command.Env = append(os.Environ(), "PATH="+node+"/bin:"+os.Getenv("PATH"), "NODE="+node, "VERSION=2.0", "RUN_URL=run", "RUN_SHA256="+digest(test.run),
		"FM_URL=deb", "FM_SHA256="+digest("deb"), "KERNEL_MODULE_TYPE=open", "HOST_SERVICES=elfin-epc ksc-monitor-daemon")
	output, _ := command.CombinedOutput()
	return string(output)
}
