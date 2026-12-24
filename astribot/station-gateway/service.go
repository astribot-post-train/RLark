package main

import (
	"errors"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/clock"
	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/discovery"
	"github.com/rlinf/rlark/astribot/station-gateway/forward"
	"github.com/rlinf/rlark/astribot/station-gateway/heal"
	"github.com/rlinf/rlark/astribot/station-gateway/identity"
	"github.com/rlinf/rlark/astribot/station-gateway/names"
	"github.com/rlinf/rlark/astribot/station-gateway/report"
	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station-gateway/wireguard"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sha256hex"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// nodeFiles are the files on the node a gateway reads and keeps besides its
// configuration; one without a path is not kept.
type nodeFiles struct {
	key           string   // the private key, in the directory of what is kept across restarts
	identity      string   // the public key, for station-agent to enroll
	observation   string   // what the interface is seen to do
	hosts         string   // the node's hosts file
	resolv        string   // the name servers the kubelet gives to pods
	machineResolv []string // the machine's own, for a document without any
}

// remove takes away a file this program publishes; one that is not there, or
// has no path, is gone already. A failure goes to report, which may exit.
func remove(path, what string, report func(string, ...any)) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		report("clear %s: %v", what, err)
	}
}

// runTunnel is the service: api is without the key, which is read here.
func runTunnel(from config.Sources, files nodeFiles, api *stationapi.Client) {
	remove(files.observation, "interface observation", log.Fatalf)
	defer os.Remove(files.observation)
	remove(report.ReadinessPath, "readiness", log.Fatalf)
	t := newTunnel(from, files, api)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	t.pass() // the first document is there for what follows
	if from.Computed != "" {
		go api.KeepNode(from.Computed, t.links.Path)
		// A hub of a site that declares discovery looks for machines that have not joined.
		go discovery.Run(t.discovery, api)
	}
	clock.Start(t.names, filepath.Dir(files.key))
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
	latest  atomic.Pointer[config.Desired]
	from    config.Sources
	files   nodeFiles
	key     wgtypes.Key
	links   *heal.Healer
	program string
	origin  statelog.Last
}

// newTunnel reads the node's key, for api too, and publishes the public one.
func newTunnel(from config.Sources, files nodeFiles, api *stationapi.Client) *tunnel {
	key := loadKey(files.key)
	api.Key = key
	directory := filepath.Dir(files.key)
	// The directory may have been created by the kubelet with a wider mode.
	if err := os.Chmod(directory, 0700); err != nil {
		log.Fatalf("protect identity directory: %v", err)
	}
	log.Printf("wireguard public key: %s", key.PublicKey())
	if files.identity != "" {
		if err := identity.Publish(files.identity, key); err != nil {
			log.Fatalf("publish identity: %v", err)
		}
	}
	// The file this process was started from, whatever stands at its path by now.
	program, err := sha256hex.OfFile("/proc/self/exe")
	if err != nil {
		log.Fatalf("read this program: %v", err)
	}
	links := heal.New(filepath.Join(directory, "link.json"), api, time.Now())
	return &tunnel{from: from, files: files, key: key, links: links, program: program}
}

// pass reconciles the kernel with the first usable document and publishes
// what came of it.
func (t *tunnel) pass() {
	data, d, source, err := t.from.Read()
	t.latest.Store(d)
	if err == nil {
		t.origin.Say("", "using the "+source+" configuration")
		// Before apply: a pass whose apply fails (the uplink lost its
		// address) is the one that most needs it.
		current, _ := wireguard.Read(d.Interface)
		t.links.Pass(d, current, time.Now())
		err = wireguard.Apply(d, t.key, &t.links.Dialling)
	}
	if err != nil {
		log.Printf("reconcile failed: %v", err)
		remove(report.ReadinessPath, "readiness", log.Printf)
		remove(t.files.observation, "interface observation", log.Printf)
		return
	}
	t.followDocument(d)
	t.publish(data, d, source)
}

// publish keeps a computed document that was reconciled and tells the probes
// and station-agent of the pass.
func (t *tunnel) publish(data []byte, d *config.Desired, source string) {
	if source == "computed" {
		if _, err := nodefile.Store(t.from.LastApplied, data, 0600); err != nil {
			log.Printf("keep last applied configuration: %v", err)
		}
	}
	if err := report.WriteReady(report.ReadinessPath, data, time.Now()); err != nil {
		log.Printf("publish readiness: %v", err)
		remove(report.ReadinessPath, "readiness", log.Printf)
	}
	if t.files.observation != "" {
		if err := report.PublishObservation(t.files.observation, d, time.Now(), t.program); err != nil {
			log.Printf("publish interface observation: %v", err)
			remove(t.files.observation, "interface observation", log.Printf)
		}
	}
}

// names are those of the latest document, and the node's tunnel address.
func (t *tunnel) names() (address string, names []tunneldoc.HostName) {
	d := t.latest.Load()
	if d == nil {
		return "", nil
	}
	return d.Address.IP.String(), d.Names
}

// discovery is what the latest document declares of it, and the node's tunnel address.
func (t *tunnel) discovery() (declared *tunneldoc.Discovery, address string) {
	d := t.latest.Load()
	if d == nil {
		return nil, ""
	}
	return d.Discovery, d.Address.IP.String()
}

// followDocument keeps what the document states beside the tunnel. The tunnel
// does not depend on it: what fails is said, and tried again with the next pass.
func (t *tunnel) followDocument(d *config.Desired) {
	if err := forward.Apply(d.Forwards, d.Interface); err != nil {
		log.Printf("forward to the site's networks: %v", err)
	}
	if t.files.hosts != "" {
		if err := names.WriteHosts(t.files.hosts, d.Names); err != nil {
			log.Printf("keep the names in %s: %v", t.files.hosts, err)
		}
	}
	if t.files.resolv != "" {
		if err := names.WriteResolv(t.files.resolv, d.DNS, t.files.machineResolv); err != nil {
			log.Printf("keep the name servers in %s: %v", t.files.resolv, err)
		}
	}
}
