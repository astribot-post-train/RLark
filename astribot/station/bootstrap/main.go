// station-bootstrap turns a machine into a node. It is the entry point of the
// installer image an operator runs once, privileged and in the host's PID and
// network namespaces:
//
//	docker run --rm --privileged --net=host --pid=host -v CA:/ca.crt:ro \
//	  -e RLARK_SERVER=https://station-api:18443 -e RLARK_CODE=<one-time code> rlark/node-bootstrap
//
// The same program runs without a container where there is no docker: the
// installer's tar (build.sh, OUT.bundle.tar) unpacked in /var/lib/rlark/bootstrap
// holds it beside the bundle, and RLark starts it there over SSH with
// RLARK_SERVER, RLARK_CODE and RLARK_CA_FILE.
//
// It copies its bundle to the host, creates the machine's WireGuard key,
// redeems the code at Station API for the tunnel configuration and a join
// token, and hands over to install.sh, which runs as a host process.
//
// With the argument "tunnel" it runs the site tunnel on the document an
// administrator put on the machine (tunnel.sh): a machine the SiteNetwork
// declares with its key reaches Station API through it, and its join command
// redeems the code there.
//
// With the argument "control-plane" it makes the machine the control plane of
// a cluster instead (control-plane.sh); that asks Station API for nothing and
// carries no credential:
//
//	docker run --rm --privileged --net=host --pid=host \
//	  -e CONTROL_PLANE_NAME=cp.<cluster-id>.rlark.internal rlark/node-bootstrap control-plane
package main

import (
	"fmt"
	"log"
	"os"
	"strings"
)

const (
	hostRoot = "/proc/1/root" // the host's filesystem, visible because of --pid=host
	stage    = "/var/lib/rlark/bootstrap"
)

// helper is a command the scripts of the bundle run this program with on the host: with as many arguments as it names
// and, where it has a name for more, any number of those.
type helper struct {
	arguments []string
	more      string
	run       func(arguments []string)
}

var helpers = map[string]helper{
	"kubelet-overrides": {arguments: []string{"NODE_FILE", "CLUSTER_FILE"}, run: func(a []string) { kubeletOverrides(a[0], a[1]) }},
	"cert-sans": {arguments: []string{"CONFIG_FILE", "PKI", "NEW_CONFIG_FILE"}, more: "ADDRESS",
		run: func(a []string) { certSANs(a[0], a[1], a[2], a[3:]) }},
	"cert-addresses":     {arguments: []string{"PKI"}, more: "ADDRESS", run: func(a []string) { certAddresses(a[0], a[1:]) }},
	"document-address":   {arguments: []string{"DOCUMENT"}, run: func(a []string) { fmt.Println(documentAddress(a[0])) }},
	"document-interface": {arguments: []string{"DOCUMENT"}, run: func(a []string) { fmt.Println(readDocument(a[0]).Interface) }},
	"document-name":      {arguments: []string{"DOCUMENT", "NAME"}, run: func(a []string) { fmt.Println(documentName(a[0], a[1])) }},
	"snapshot-serve":     {arguments: []string{"ADDRESS", "NODE", "DIR", "PKI"}, run: func(a []string) { snapshotServe(a[0], a[1], a[2], a[3]) }},
	"snapshot-fetch": {arguments: []string{"ADDRESS", "NAME", "DIR"}, run: func(a []string) {
		if err := snapshotFetch(a[0], a[1], a[2]); err != nil {
			log.Fatal(err)
		}
	}},
}

// call runs the helper named command, or ends with its usage.
func (h helper) call(command string, arguments []string) {
	usage := "station-bootstrap " + command + " " + strings.Join(h.arguments, " ")
	if h.more != "" {
		usage += " [" + h.more + "...]"
	}
	tooFew, tooMany := len(arguments) < len(h.arguments), h.more == "" && len(arguments) > len(h.arguments)
	if tooFew || tooMany {
		log.Fatal("usage: " + usage)
	}
	h.run(arguments)
}

func main() {
	log.SetFlags(log.Ltime)
	command, arguments := "", []string{}
	if len(os.Args) > 1 {
		command, arguments = os.Args[1], os.Args[2:]
	}
	if helper, ok := helpers[command]; ok {
		helper.call(command, arguments)
		return
	}
	if os.Geteuid() != 0 {
		log.Fatal("this must run as root: start the command with sudo, and give the container no other user")
	}
	if os.Getenv("PHASE") != "" {
		onHost("upgrade.sh")
		return
	}
	switch command {
	case "control-plane":
		onHost("control-plane.sh", arguments...)
	case "tunnel":
		onHost("tunnel.sh")
	case "volumes":
		onHost("volumes.sh", arguments...)
	default:
		join()
	}
}
