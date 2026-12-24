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
)

const (
	hostRoot = "/proc/1/root" // the host's filesystem, visible because of --pid=host
	stage    = "/var/lib/rlark/bootstrap"
)

func main() {
	log.SetFlags(log.Ltime)
	command := ""
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	switch {
	case command == "kubelet-overrides" && len(os.Args) == 4:
		kubeletOverrides(os.Args[2], os.Args[3])
	case command == "cert-sans" && len(os.Args) > 4:
		certSANs(os.Args[2], os.Args[3], os.Args[4], os.Args[5:])
	case command == "cert-addresses" && len(os.Args) > 2:
		certAddresses(os.Args[2], os.Args[3:])
	case command == "document-address" && len(os.Args) == 3:
		fmt.Println(documentAddress(os.Args[2]))
	case command == "document-interface" && len(os.Args) == 3:
		fmt.Println(readDocument(os.Args[2]).Interface)
	case command == "document-name" && len(os.Args) == 4:
		fmt.Println(documentName(os.Args[2], os.Args[3]))
	case command == "snapshot-serve" && len(os.Args) == 6:
		snapshotServe(os.Args[2], os.Args[3], os.Args[4], os.Args[5])
	case command == "snapshot-fetch" && len(os.Args) == 5:
		if err := snapshotFetch(os.Args[2], os.Args[3], os.Args[4]); err != nil {
			log.Fatal(err)
		}
	case os.Geteuid() != 0:
		log.Fatal("this must run as root: start the command with sudo, and give the container no other user")
	case os.Getenv("PHASE") != "":
		onHost("upgrade.sh")
	case command == "control-plane":
		onHost("control-plane.sh", os.Args[2:]...)
	case command == "tunnel":
		onHost("tunnel.sh")
	case command == "volumes":
		onHost("volumes.sh", os.Args[2:]...)
	default:
		join()
	}
}
