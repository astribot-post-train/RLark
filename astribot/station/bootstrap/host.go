package main

import (
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// asUnit runs a script of the bundle (command: its path and arguments, given
// to systemd as they are) as a unit of the host's systemd, its output into
// logFile, and shows that log: this program runs in a pod of the node, which
// the script ends (the node leaves its cluster, or its control plane stops).
// The unit goes on. It is given the settings whose names begin as listed, and no more,
// each name once (the last value stands): the systemd of Ubuntu 20.04 refuses
// a unit whose environment names a variable twice (PATH: the container's and
// ours) or holds a line break (RLARK_CA) with "Invalid environment block".
// A script that fails fails this program, and so its Job: the failed unit stays
// loaded (no --collect), and the next run of it clears it.
func asUnit(unit, logFile string, settings []string, command []string, begin ...string) {
	given := unitSettings(settings, begin)
	arguments := []string{"--unit", unit, "--quiet", "--property=StandardOutput=file:" + logFile, "--property=StandardError=inherit"}
	names := []string{}
	for _, setting := range given {
		arguments = append(arguments, "--setenv="+setting)
		names = append(names, settingName(setting))
	}
	_ = os.Remove(logFile)
	_ = exec.Command("systemctl", "reset-failed", unit).Run()
	arguments = append(append(arguments, "/bin/sh"), command...)
	if output, err := exec.Command("systemd-run", arguments...).CombinedOutput(); err != nil {
		log.Fatalf("start %s (settings %s): %v: %s", unit, strings.Join(names, " "), err, output)
	}
	log.Printf("running as %s.service; its log is %s", unit, logFile)
	followUnit(unit, logFile)
}

func settingName(setting string) string {
	name, _, _ := strings.Cut(setting, "=")
	return name
}

// unitSettings are the settings whose names begin as listed, each name once with its last value.
func unitSettings(settings, begin []string) []string {
	given := []string{}
	for _, setting := range settings {
		name := settingName(setting)
		if !slices.ContainsFunc(begin, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) {
			continue
		}
		if at := slices.IndexFunc(given, func(other string) bool { return settingName(other) == name }); at >= 0 {
			given[at] = setting
		} else {
			given = append(given, setting)
		}
	}
	return given
}

// followUnit shows the unit's log until the unit has ended, and fails if it failed.
func followUnit(unit, logFile string) {
	for shown := 0; ; time.Sleep(time.Second) {
		// Asked before the log is read: the last lines are there once it has ended.
		state, _ := exec.Command("systemctl", "is-active", unit).Output()
		if data, err := os.ReadFile(logFile); err == nil && len(data) > shown {
			os.Stdout.Write(data[shown:])
			shown = len(data)
		}
		switch strings.TrimSpace(string(state)) {
		case "failed":
			log.Fatalf("%s.service failed; its log is %s", unit, logFile)
		case "inactive":
			return
		}
	}
}

func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(to, strings.TrimPrefix(path, from))
		if entry.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		return replaceFile(path, target)
	})
}

// replaceFile puts a copy of the file from in the place of to, never writing
// into the file there: it may be running (the snapshot service of a control
// plane that was handed over).
func replaceFile(from, to string) error {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	return writeWhole(to, source, info.Mode().Perm())
}

// writeWhole gives the file its name once it is whole, by a rename.
func writeWhole(path string, from io.Reader, mode fs.FileMode) error {
	to, err := os.OpenFile(path+".new", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, from)
	if err := errors.Join(err, to.Close()); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// onHost is the other use of the image: a script of the bundle that needs
// nothing from Station API runs as a host process. upgrade.sh, from a Job
// pinned to a node, takes that node's Kubernetes one minor version up;
// control-plane.sh makes the machine a cluster's control plane; volumes.sh
// moves a node's data into its volumes.
func onHost(script string, arguments ...string) {
	enterHost()
	settings := append(os.Environ(), "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	// From a Job on the node (RLARK_DETACH): the script ends the Job's own pod.
	if os.Getenv("RLARK_DETACH") != "" {
		name := strings.TrimSuffix(script, ".sh")
		asUnit("rlark-"+name, stage+"/"+name+".log", settings, append([]string{stage + "/" + script}, arguments...),
			"CONTROL_PLANE_", "POD_", "SERVICE_", "FROM_", "SUCCESSOR", "ETCD_", "SYSTEM_RESERVED_",
			"NODE_NAME", "NODE_VOLUMES", "WORKLOADS", "TUNNEL_INTERFACE", "PATH")
		return
	}
	runOnHost(script, settings, arguments...)
}

// enterHost puts the bundle and this program on the host, where the image
// started it, and enters the host's filesystem there. The scripts call this
// program again on the host (kubelet-overrides, document-address, snapshot-fetch, cert-sans).
func enterHost() {
	if !onMachine() {
		log.Print("copying the bundle to the host")
		if err := copyTree("/bundle", hostRoot+stage); err != nil {
			log.Fatalf("copy the bundle: %v", err)
		}
		if err := replaceFile("/station-bootstrap", hostRoot+stage+"/station-bootstrap"); err != nil {
			log.Fatal(err)
		}
	}
	if err := syscall.Chroot(hostRoot); err != nil {
		log.Fatalf("enter the host filesystem (the container must be privileged, with --pid=host): %v", err)
	}
	if err := os.Chdir(stage); err != nil {
		log.Fatal(err)
	}
}

// onMachine says whether this program was started on the machine itself,
// from the bundle as it was unpacked there (the installer's tar, sent over
// SSH), not as the entry point of the installer image: the bundle then lies
// where it belongs already.
func onMachine() bool {
	self, err := os.Executable()
	return err == nil && filepath.Dir(self) == stage
}

// runOnHost runs a script of the bundle as a process of the host. After the
// chroot this program sees the host's files but is still in its container's
// namespaces; kubeadm reads the mount table to find the cgroup hierarchy, so
// the script is started through the host's nsenter (util-linux) in the
// namespaces of PID 1. util-linux puts nsenter in /usr/bin on Debian, Ubuntu
// and RHEL alike; a host without it fails here instead of running kubeadm in
// the container's namespaces.
func runOnHost(script string, settings []string, arguments ...string) {
	command := []string{"-t", "1", "-m", "-u", "-i", "-n", "-p", "--", "/bin/sh", stage + "/" + script}
	run := exec.Command("/usr/bin/nsenter", append(command, arguments...)...)
	run.Stdout, run.Stderr, run.Env = os.Stdout, os.Stderr, settings
	if err := run.Run(); err != nil {
		log.Fatalf("%s: %v", strings.TrimSuffix(script, ".sh"), err)
	}
}
