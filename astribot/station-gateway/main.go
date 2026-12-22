// station-gateway is a minimal WireGuard bootstrap reconciler. It manages only
// the explicitly named and labelled link and its protocol-tagged routes.
package main

import (
	"bytes"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

var (
	configPath      = flag.String("config", "", "optional static configuration written by the installer, for a machine's own service")
	computedPath    = flag.String("computed-config", os.Getenv("STATION_GATEWAY_COMPUTED_CONFIG"), "optional configuration stored by station-agent from this node's enrollment; preferred over --config")
	identityPath    = flag.String("identity-file", os.Getenv("STATION_GATEWAY_IDENTITY_FILE"), "optional file to publish the public key in, for station-agent to enroll")
	prune           = flag.Bool("prune-routes", os.Getenv("STATION_GATEWAY_PRUNE_ROUTES") == "true", "remove this program's routes on its own interface when the configuration drops them")
	keyPath         = flag.String("key", "/var/lib/station/wg/private.key", "node-local private key")
	check           = flag.Bool("check", false, "check recent reconciliation readiness")
	status          = flag.Bool("status", false, "show non-secret WireGuard peer status as JSON")
	observationPath = flag.String("observation-file", os.Getenv("STATION_GATEWAY_OBSERVATION_FILE"), "optional non-secret interface observation file")
	hostsPath       = flag.String("hosts-file", os.Getenv("STATION_GATEWAY_HOSTS_FILE"), "optional hosts file of the node, in which the configuration's names are kept")
	resolvPath      = flag.String("resolv-file", os.Getenv("STATION_GATEWAY_RESOLV_FILE"), "optional file in which the configuration's name servers are kept, for the kubelet to give to pods; without any, the machine's own")
	machineResolv   = cmp.Or(os.Getenv("STATION_GATEWAY_MACHINE_RESOLV"), "/run/systemd/resolve/resolv.conf,/etc/resolv.conf")
	publicKey       = flag.Bool("public-key", false, "create the node's key if it has none, print the public key and exit")
	await           = flag.Bool("await-peers", false, "wait until a peer the --config document dials answers the running tunnel; fail when Station API's verdict on the peers' reports says none will")
	keepPath        = flag.String("keep-host-program", "", "instead of running the tunnel: keep the machine's own station-gateway, this file as the container sees it, at this program's version")
	keepName        = flag.String("host-program-name", "/opt/rlark/bin/station-gateway", "the machine's station-gateway as its unit names it")
	dropIn          = flag.String("unit-drop-in-directory", "", "with --keep-host-program: the drop-in directory of the machine's unit, as the container sees it")
	settled         = flag.Bool("host-program-settled", false, "with --keep-host-program: exit 0 unless a new program is on trial, this version was rejected, or the machine has this version and does not run it")
	apiDirectory    = flag.String("station-api-directory", "", "with --keep-host-program: the directory of the machine's service configuration, as the container sees it, in which to keep station-api.json and the CA")
	apiURL          = flag.String("station-api-url", "", "with --station-api-directory: Station API's address, as the machine reaches it")
	apiCA           = flag.String("station-api-ca", "", "with --station-api-directory: the file that holds the CA of Station API's certificate")
)

func main() {
	flag.Parse()
	from := sources{static: *configPath, computed: *computedPath}
	if *computedPath != "" {
		from.lastApplied = filepath.Join(filepath.Dir(*keyPath), "last-applied.json")
	}
	switch {
	case *keepPath != "":
		keepHostProgram()
	case *publicKey:
		fmt.Println(loadKey().PublicKey())
	case *await:
		if err := awaitPeers(*configPath, loadKey()); err != nil {
			log.Fatal(err)
		}
	case *check && *status:
		log.Fatal("check and status are mutually exclusive")
	case *status:
		printStatus(from)
	case *check:
		data, _, _, err := from.read()
		if err == nil {
			err = checkReady(data, readinessPath, time.Now())
		}
		if err != nil {
			log.Printf("not ready: %v", err)
			os.Exit(1)
		}
	default:
		runTunnel(from)
	}
}

func loadKey() wgtypes.Key {
	key, err := keyFile(*keyPath)
	if err != nil {
		log.Fatalf("load identity: %v", err)
	}
	return key
}

func keepHostProgram() {
	k, err := newKeeper(*keepPath, *keepName, *observationPath, *dropIn)
	if err != nil {
		log.Fatalf("keep host program: %v", err)
	}
	k.apiDirectory, k.apiURL, k.apiCA = *apiDirectory, *apiURL, *apiCA
	if *settled {
		if err := k.settledState(); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	k.run(stop)
}

func printStatus(from sources) {
	_, configured, _, err := from.read()
	if err != nil {
		log.Fatalf("read config: %v", err)
	}
	client, err := wgctrl.New()
	if err != nil {
		log.Fatalf("open wireguard: %v", err)
	}
	defer client.Close()
	device, err := client.Device(configured.Interface)
	if err != nil {
		log.Fatalf("read wireguard device: %v", err)
	}
	if err := writeStatus(os.Stdout, device); err != nil {
		log.Fatalf("write status: %v", err)
	}
}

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

// askOwn asks Station API for the node's own document and gives it the link
// record, apart from the passes: asking must not wait for a pass, nor a pass
// for an answer.
func askOwn(key wgtypes.Key, linkPath string) {
	directory := filepath.Dir(*configPath)
	var reported []byte
	forgotten := time.Now()
	for said, linkSaid := "", ""; ; time.Sleep(30 * time.Second) {
		if state := ownDocument(directory, key, *computedPath); state != said {
			if said = state; state == "" {
				state = stationAPIFile + " is gone: not asking"
			}
			log.Printf("own document: %s", state)
		}
		// RLark keeps the record's only copy on the node's RLark Node (rlark.io/link), which a Node
		// made anew lacks: sent when it changed, and again every 10 minutes.
		if time.Since(forgotten) >= 10*time.Minute {
			reported, forgotten = nil, time.Now()
		}
		var state string
		if reported, state = reportLink(directory, key, linkPath, reported); state != "" && state != linkSaid {
			linkSaid = state
			log.Printf("link record: %s", state)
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
	origin  string
}

// pass reconciles the kernel with the first usable document and publishes
// what came of it.
func (t *tunnel) pass() {
	data, d, source, err := t.from.read()
	t.latest.Store(d)
	if err == nil {
		if source != t.origin {
			t.origin = source
			log.Printf("using the %s configuration", source)
		}
		// Before apply: a pass whose apply fails (the uplink lost its
		// address) is the one that most needs it.
		var current *wgtypes.Device
		if client, err := wgctrl.New(); err == nil {
			current, _ = client.Device(d.Interface)
			client.Close()
		}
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
	// The tunnel does not depend on its forwards or on these files: what fails
	// is said, and tried again with the next pass.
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
	if source == "computed" {
		if saved, readErr := os.ReadFile(t.from.lastApplied); readErr != nil || !bytes.Equal(saved, data) {
			if err := replaceFile(t.from.lastApplied, bytes.NewReader(data), 0600); err != nil {
				log.Printf("keep last applied configuration: %v", err)
			}
		}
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
