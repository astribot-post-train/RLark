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
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	hostRoot = "/proc/1/root" // the host's filesystem, visible because of --pid=host
	stage    = "/var/lib/rlark/bootstrap"
)

type answer struct {
	State         string          `json:"state"`
	Reason        string          `json:"reason"`
	ClusterID     string          `json:"cluster_id"`
	NodeName      string          `json:"node_name"`
	TunnelAddress string          `json:"tunnel_address"`
	Config        json.RawMessage `json:"config"`
	Join          struct {
		APIServer  string `json:"api_server"`
		Token      string `json:"token"`
		CACertHash string `json:"ca_cert_hash"`
	} `json:"join"`
	// ControlPlane makes the machine its new cluster's control plane instead of a worker.
	ControlPlane *struct {
		Name          string `json:"name"`
		PodSubnet     string `json:"pod_subnet"`
		ServiceSubnet string `json:"service_subnet"`
	} `json:"control_plane"`
	Labels string `json:"labels"`
	Taints string `json:"taints"`
	// The node's volumes, "NAME=SIZE:PATH,..." (lib.sh, volumes).
	Volumes string `json:"volumes"`
}

func main() {
	log.SetFlags(log.Ltime)
	command := ""
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	switch {
	case command == "kubelet-overrides" && len(os.Args) == 4:
		kubeletOverrides(os.Args[2], os.Args[3])
	case command == "cert-sans" && len(os.Args) > 3:
		certSANs(os.Args[2], os.Args[3], os.Args[4:])
	case command == "controller-manager-arg" && len(os.Args) == 5:
		controllerManagerArg(os.Args[2], os.Args[3], os.Args[4])
	case command == "cert-addresses" && len(os.Args) > 2:
		certAddresses(os.Args[2], os.Args[3:])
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

// join redeems the code at Station API and makes the machine a worker of its
// cluster (install.sh) or the control plane of a new one (control-plane.sh).
func join() {
	server, code := os.Getenv("RLARK_SERVER"), os.Getenv("RLARK_CODE")
	client, ca := stationAPI(server, code)
	// Before anything is put on the machine and before the code is spent: it
	// is also what the device before this machine fetches its uplink setup with.
	if err := uplinkCheck(server, hostRoot); err != nil {
		log.Fatal(err)
	}
	enterHost()
	key, err := exec.Command(stage+"/bin/station-gateway", "--public-key").Output()
	if err != nil {
		log.Fatalf("create the WireGuard key: %v", err)
	}
	publicKey := strings.TrimSpace(string(key))
	granted := redeem(client, server, code, publicKey)
	log.Printf("admitted as %s in %s, tunnel address %s", granted.NodeName, granted.ClusterID, granted.TunnelAddress)

	var tunnel struct {
		Interface string `json:"interface"`
		Peers     []struct {
			AllowedIPs []string `json:"allowedIPs"`
		} `json:"peers"`
	}
	if err := json.Unmarshal(granted.Config, &tunnel); err != nil || tunnel.Interface == "" || len(tunnel.Peers) == 0 {
		log.Fatalf("the tunnel configuration names no interface or no peer: %v", err)
	}
	// Where the tunnel service asks for the machine's document from now on,
	// with the machine's key and before any pod of it runs (station-gateway,
	// document.go). The keeper in the node's pod keeps the same two files.
	pointer, _ := json.Marshal(struct {
		URL string `json:"url"`
		CA  string `json:"ca"`
	}{server, "ca.crt"})
	for name, data := range map[string][]byte{stage + "/ca.crt": ca, "/etc/rlark/station/bootstrap.json": granted.Config,
		"/etc/rlark/station/ca.crt": ca, "/etc/rlark/station/station-api.json": append(pointer, '\n')} {
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0644); err != nil {
			log.Fatal(err)
		}
	}
	settings := append(os.Environ(), "PATH=/opt/rlark/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "NODE_NAME="+granted.NodeName)
	if c := granted.ControlPlane; c != nil {
		// WORKLOADS: the cluster's first machine runs its work too.
		runOnHost("control-plane.sh", append(settings, "CONTROL_PLANE_NAME="+c.Name, "POD_SUBNET="+c.PodSubnet, "SERVICE_SUBNET="+c.ServiceSubnet, "WORKLOADS=yes"))
		if err := handOver(client, server, code, publicKey); err != nil {
			log.Fatal(err)
		}
		log.Printf("handed over to RLark, which installs its part now: the console shows cluster %s when it is online", granted.ClusterID)
		return
	}
	settings = append(settings, "TUNNEL_ADDRESS="+granted.TunnelAddress, "TUNNEL_INTERFACE="+tunnel.Interface,
		"JOIN_API_SERVER="+granted.Join.APIServer, "JOIN_TOKEN="+granted.Join.Token, "JOIN_CA_HASH="+granted.Join.CACertHash,
		"NODE_LABELS="+granted.Labels, "NODE_TAINTS="+granted.Taints, "NODE_VOLUMES="+granted.Volumes)
	// RLARK_MIGRATE: the Job of hack/migrate-node.sh moves a node of one cluster
	// into another; whether the site still moves nodes with it is not verified.
	if os.Getenv("RLARK_MIGRATE") != "" {
		asUnit("rlark-node-migrate", stage+"/install.log", settings, []string{stage + "/install.sh"}, "RLARK_MIGRATE", "NODE_", "TUNNEL_", "JOIN_", "PATH")
		return
	}
	runOnHost("install.sh", settings)
}

// stationAPI is the client of Station API, which the machine trusts by the CA
// it was given, once the machine's clock is seen to agree with the server's.
func stationAPI(server, code string) (*http.Client, []byte) {
	caFile := "/ca.crt"
	if named := os.Getenv("RLARK_CA_FILE"); named != "" {
		caFile = named
	}
	ca, err := os.ReadFile(caFile)
	if err != nil && os.Getenv("RLARK_CA") != "" {
		// migrate-node.sh's Job (RLARK_MIGRATE) hands the CA over in the environment.
		ca, err = []byte(os.Getenv("RLARK_CA")), nil
	}
	if server == "" || code == "" || err != nil {
		log.Fatal("RLARK_SERVER, RLARK_CODE and the CA (/ca.crt, RLARK_CA_FILE or RLARK_CA) are required")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		log.Fatal("/ca.crt holds no certificate")
	}
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}

	// A wrong clock fails later in ways that do not name it: certificates
	// that are "not yet valid", a join token that has "expired". The cluster
	// dates its certificates five minutes back.
	response, err := client.Get(server + "/healthz")
	if err != nil {
		log.Fatalf("Station API is not reachable at %s: %v", server, err)
	}
	response.Body.Close()
	if at, err := http.ParseTime(response.Header.Get("Date")); err == nil {
		// A machine its vendor holds joins no cluster: its clock is set when RLark takes it over.
		held := os.Getenv("RLARK_HOLDER") == "vendor"
		if skew := time.Since(at); !held && skew.Abs() > 4*time.Minute {
			log.Fatalf("this machine's clock is %s off the server's; set the clock and run again", skew.Round(time.Second))
		}
	}

	return client, ca
}

// redeem spends the code for the machine's admission. Station API says what
// the machine waits for (the controller; the site's registry cache being
// filled, which takes its time on a new site), and the machine waits as long
// as it is told, up to an hour. A 503 (the management plane, or the machine's
// cluster, does not answer) or 429 (too many wrong codes) is borne for two
// minutes, like no answer at all.
func redeem(client *http.Client, server, code, publicKey string) answer {
	request, _ := json.Marshal(map[string]string{"code": code, "public_key": publicKey})
	var granted answer
	for began, heard, said := time.Now(), time.Now(), ""; ; time.Sleep(2 * time.Second) {
		response, err := client.Post(server+"/v1/bootstrap/redeem", "application/json", bytes.NewReader(request))
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
			response.Body.Close()
			_ = json.Unmarshal(body, &granted)
			if granted.State == "ready" {
				return granted
			}
			reason := granted.Reason
			switch response.StatusCode {
			case http.StatusAccepted:
				heard = time.Now()
			case http.StatusServiceUnavailable, http.StatusTooManyRequests:
				reason = fmt.Sprintf("Station API answers %d: %s", response.StatusCode, bytes.TrimSpace(body))
				err = errors.New(reason)
			default:
				log.Fatalf("the code was refused (%d): %s", response.StatusCode, body)
			}
			if reason != said {
				said = reason
				log.Printf("waiting: %s", said)
			}
		}
		if time.Since(heard) > 2*time.Minute {
			log.Fatalf("Station API has not been able to answer for two minutes: %v", err)
		}
		if time.Since(began) > time.Hour {
			log.Fatalf("not admitted after an hour: %s", granted.Reason)
		}
	}
}
