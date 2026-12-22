package main

import (
	"bytes"
	"errors"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// remove takes away a file this program publishes; one that is not there is gone already.
func remove(path, what string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("clear %s: %v", what, err)
	}
}

func runTunnel(from sources) {
	if *observationPath != "" {
		if err := os.Remove(*observationPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Fatalf("clear interface observation: %v", err)
		}
		defer os.Remove(*observationPath)
	}
	if err := os.Remove(readinessPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatalf("clear readiness: %v", err)
	}
	key := loadKey()
	// The directory may have been created by the kubelet with a wider mode.
	if err := os.Chmod(filepath.Dir(*keyPath), 0700); err != nil {
		log.Fatalf("protect identity directory: %v", err)
	}
	log.Printf("wireguard public key: %s", key.PublicKey())
	if *identityPath != "" {
		if err := publishIdentity(*identityPath, key); err != nil {
			log.Fatalf("publish identity: %v", err)
		}
	}
	// The file this process was started from, whatever stands at its path by now.
	program, err := digest("/proc/self/exe")
	if err != nil {
		log.Fatalf("read this program: %v", err)
	}
	linkPath := filepath.Join(filepath.Dir(*keyPath), "link.json")
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	t := tunnel{from: from, key: key, links: newHealer(linkPath, time.Now()), program: program}
	t.pass() // the first document is there for what follows
	if *computedPath != "" {
		go askOwn(key, linkPath)
		// A hub of a site that declares discovery looks for machines that have not joined.
		go discover(t.latest.Load, filepath.Dir(*configPath), key)
	}
	go timeService(t.latest.Load)
	go keepClock(t.latest.Load, filepath.Dir(*keyPath))
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			t.pass()
		}
	}
}

// tunnel is what the passes of runTunnel share.
type tunnel struct {
	// latest is the document the last pass read, nil when none was usable: what the other goroutines go by.
	latest  atomic.Pointer[desired]
	from    sources
	key     wgtypes.Key
	links   *healer
	program string
	origin  lastSaid
}

// pass reconciles the kernel with the first usable document and publishes
// what came of it.
func (t *tunnel) pass() {
	data, d, source, err := t.from.read()
	t.latest.Store(d)
	if err == nil {
		t.origin.say("", "using the "+source+" configuration")
		// Before apply: a pass whose apply fails (the uplink lost its
		// address) is the one that most needs it.
		current, _ := readDevice(d.Interface)
		t.links.pass(d, current, time.Now())
		err = apply(d, t.key, *prune)
	}
	if err != nil {
		log.Printf("reconcile failed: %v", err)
		remove(readinessPath, "readiness")
		if *observationPath != "" {
			remove(*observationPath, "interface observation")
		}
		return
	}
	followDocument(d)
	if source == "computed" {
		t.keepLastApplied(data)
	}
	if err := writeReady(readinessPath, data, time.Now()); err != nil {
		log.Printf("publish readiness: %v", err)
		remove(readinessPath, "readiness")
	}
	if *observationPath != "" {
		if err := publishObservation(*observationPath, d, time.Now(), t.program); err != nil {
			log.Printf("publish interface observation: %v", err)
			remove(*observationPath, "interface observation")
		}
	}
}

// followDocument keeps what the document states beside the tunnel. The tunnel
// does not depend on it: what fails is said, and tried again with the next pass.
func followDocument(d *desired) {
	if err := applyForwards(d.Forwards, d.Interface); err != nil {
		log.Printf("forward to the site's networks: %v", err)
	}
	if *hostsPath != "" {
		if err := writeNames(*hostsPath, d.Names); err != nil {
			log.Printf("keep the names in %s: %v", *hostsPath, err)
		}
	}
	if *resolvPath != "" {
		if err := writeResolv(*resolvPath, d.DNS, strings.Split(machineResolv, ",")); err != nil {
			log.Printf("keep the name servers in %s: %v", *resolvPath, err)
		}
	}
}

func (t *tunnel) keepLastApplied(data []byte) {
	if saved, err := os.ReadFile(t.from.lastApplied); err == nil && bytes.Equal(saved, data) {
		return
	}
	if err := replaceFile(t.from.lastApplied, bytes.NewReader(data), 0600); err != nil {
		log.Printf("keep last applied configuration: %v", err)
	}
}
