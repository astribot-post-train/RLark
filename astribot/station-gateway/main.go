// station-gateway is a minimal WireGuard bootstrap reconciler. It manages only
// the explicitly named and labelled link and its protocol-tagged routes.
package main

import (
	"cmp"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/await"
	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/hostprogram"
	"github.com/rlinf/rlark/astribot/station-gateway/identity"
	"github.com/rlinf/rlark/astribot/station-gateway/report"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station-gateway/wireguard"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

var (
	// The modes; without one of them this is the service, which runs the tunnel.
	keepPath = flag.String("keep-host-program", "",
		"instead of running the tunnel: keep the machine's own station-gateway, "+
			"this file as the container sees it, at this program's version")
	publicKey  = flag.Bool("public-key", false, "create the node's key if it has none, print the public key and exit")
	awaitPeers = flag.Bool("await-peers", false,
		"wait until a peer the --config document dials answers the running tunnel; "+
			"fail when Station API's verdict on the peers' reports says none will")
	status = flag.Bool("status", false, "show non-secret WireGuard peer status as JSON")
	check  = flag.Bool("check", false, "check recent reconciliation readiness")

	// The node's document and key, for every mode but --keep-host-program.
	configPath = flag.String("config", "",
		"optional static configuration written by the installer, for a machine's own service")
	computedPath = flag.String("computed-config", os.Getenv("STATION_GATEWAY_COMPUTED_CONFIG"),
		"optional configuration stored by station-agent from this node's enrollment; preferred over --config")
	keyPath = flag.String("key", "/var/lib/station/wg/private.key", "node-local private key")

	// For the service and --keep-host-program.
	observationPath = flag.String("observation-file", os.Getenv("STATION_GATEWAY_OBSERVATION_FILE"),
		"optional non-secret interface observation file")
	apiURL = flag.String("station-api-url", os.Getenv("STATION_API_URL"),
		"Station API's address, for a hub whose tunnel a pod runs; "+
			"with --station-api-directory: the address to keep there, as the machine reaches it")
	apiCA = flag.String("station-api-ca", os.Getenv("STATION_API_CA_FILE"),
		"the file that holds the CA of Station API's certificate, for --station-api-url")

	// For the service alone.
	identityPath = flag.String("identity-file", os.Getenv("STATION_GATEWAY_IDENTITY_FILE"),
		"optional file to publish the public key in, for station-agent to enroll")
	hostsPath = flag.String("hosts-file", os.Getenv("STATION_GATEWAY_HOSTS_FILE"),
		"optional hosts file of the node, in which the configuration's names are kept")
	resolvPath = flag.String("resolv-file", os.Getenv("STATION_GATEWAY_RESOLV_FILE"),
		"optional file in which the configuration's name servers are kept, "+
			"for the kubelet to give to pods; without any, the machine's own")
	machineResolv = cmp.Or(os.Getenv("STATION_GATEWAY_MACHINE_RESOLV"), "/run/systemd/resolve/resolv.conf,/etc/resolv.conf")

	// For --keep-host-program alone, which the station-agent-host DaemonSet runs.
	keepName = flag.String("host-program-name", "/opt/rlark/bin/station-gateway",
		"the machine's station-gateway as its unit names it")
	dropIn = flag.String("unit-drop-in-directory", "",
		"with --keep-host-program: the drop-in directory of the machine's unit, as the container sees it")
	settled = flag.Bool("host-program-settled", false,
		"with --keep-host-program: exit 0 unless a new program is on trial, "+
			"this version was rejected, or the machine has this version and does not run it")
	apiDirectory = flag.String("station-api-directory", "",
		"with --keep-host-program: the directory of the machine's service configuration, "+
			"as the container sees it, in which to keep station-api.json and the CA")
)

func main() {
	flag.Bool("prune-routes", true,
		"changes nothing: routes the configuration drops are always removed; the units of installed machines pass it")
	flag.Parse()
	from := config.Sources{Static: *configPath, Computed: *computedPath}
	if *computedPath != "" {
		from.LastApplied = filepath.Join(filepath.Dir(*keyPath), "last-applied.json")
	}
	switch {
	case *keepPath != "":
		keepHostProgram()
	case *publicKey:
		fmt.Println(loadKey(*keyPath).PublicKey())
	case *awaitPeers:
		if err := await.Peers(*configPath, loadKey(*keyPath)); err != nil {
			log.Fatal(err)
		}
	case *status:
		printStatus(from)
	case *check:
		checkReady(from)
	default:
		remove(*observationPath, "interface observation", log.Fatalf)
		remove(report.ReadinessPath, "readiness", log.Fatalf)
		runTunnel(from, nodeFiles{key: *keyPath, identity: *identityPath, observation: *observationPath,
			hosts: *hostsPath, resolv: *resolvPath, machineResolv: strings.Split(machineResolv, ",")},
			&stationapi.Client{Directory: filepath.Dir(*configPath), Key: loadKey(*keyPath), HubURL: *apiURL, HubCAFile: *apiCA})
	}
}

func keepHostProgram() {
	api := stationapi.Source{Directory: *apiDirectory, URL: *apiURL, CAFile: *apiCA}
	k, err := hostprogram.New(*keepPath, *keepName, *observationPath, *dropIn, api)
	if err != nil {
		log.Fatalf("keep host program: %v", err)
	}
	if *settled {
		if err := k.Readiness(); err != nil {
			log.Fatal(err)
		}
		return
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	k.Run(stop)
}

func loadKey(path string) wgtypes.Key {
	key, err := identity.Key(path)
	if err != nil {
		log.Fatalf("load identity: %v", err)
	}
	return key
}

func checkReady(from config.Sources) {
	configured, err := from.Read()
	if err == nil {
		err = report.CheckReady(configured.Data, report.ReadinessPath, time.Now())
	}
	if err != nil {
		log.Fatalf("not ready: %v", err)
	}
}

func printStatus(from config.Sources) {
	configured, err := from.Read()
	if err != nil {
		log.Fatalf("read config: %v", err)
	}
	device, err := wireguard.Read(configured.Desired.Interface)
	if err != nil {
		log.Fatal(err)
	}
	if err := report.WriteStatus(os.Stdout, device); err != nil {
		log.Fatalf("write status: %v", err)
	}
}
