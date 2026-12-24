package main

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station/admission"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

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

	tunnel := tunnelInterface(granted.Config)
	storeDocument(server, ca, granted.Config)
	settings := append(os.Environ(),
		"PATH=/opt/rlark/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"NODE_NAME="+granted.NodeName,
		"TUNNEL_ADDRESS="+granted.TunnelAddress,
	)
	if granted.ControlPlane != nil {
		runOnHost("control-plane.sh", append(settings, controlPlaneSettings(granted)...))
		if err := registerControlPlane(client, server, code, publicKey); err != nil {
			log.Fatal(err)
		}
		log.Printf("handed over to RLark, which installs its part now: the console shows cluster %s when it is online", granted.ClusterID)
		return
	}
	settings = append(settings, workerSettings(granted, tunnel)...)
	// RLARK_MIGRATE: the Job of hack/migrate-node.sh moves a node of one cluster into another.
	if os.Getenv("RLARK_MIGRATE") != "" {
		asUnit("rlark-node-migrate", stage+"/install.log", settings, []string{stage + "/install.sh"},
			"RLARK_MIGRATE", "NODE_", "TUNNEL_", "JOIN_", "PATH")
		return
	}
	runOnHost("install.sh", settings)
}

// controlPlaneSettings are the parameters of control-plane.sh for the first machine of a new cluster, which runs its work too.
func controlPlaneSettings(granted nodeapi.RedeemAnswer) []string {
	return []string{
		"CONTROL_PLANE_NAME=" + granted.ControlPlane.Name,
		"POD_SUBNET=" + granted.ControlPlane.PodSubnet,
		"SERVICE_SUBNET=" + granted.ControlPlane.ServiceSubnet,
		"WORKLOADS=yes",
	}
}

// workerSettings are the parameters of install.sh.
func workerSettings(granted nodeapi.RedeemAnswer, tunnel string) []string {
	return []string{
		"TUNNEL_INTERFACE=" + tunnel,
		"JOIN_API_SERVER=" + granted.Join.APIServer,
		"JOIN_TOKEN=" + granted.Join.Token,
		"JOIN_CA_HASH=" + granted.Join.CACertHash,
		"NODE_LABELS=" + granted.Labels,
		"NODE_TAINTS=" + granted.Taints,
	}
}

// tunnelInterface is the interface a tunnel configuration names; one that names
// none, or no peer, ends the run.
func tunnelInterface(config json.RawMessage) string {
	var tunnel tunneldoc.NodeConfig
	if err := json.Unmarshal(config, &tunnel); err != nil || tunnel.Interface == "" || len(tunnel.Peers) == 0 {
		log.Fatalf("the tunnel configuration names no interface or no peer: %v", err)
	}
	return tunnel.Interface
}

// storeDocument leaves on the machine the document it was admitted with, before
// any pod of it runs. The keeper in the node's pod keeps the same files.
func storeDocument(server string, ca, document []byte) {
	const directory = "/etc/rlark/station"
	if err := os.MkdirAll(directory, 0755); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(stage+"/ca.crt", ca, 0644); err != nil {
		log.Fatal(err)
	}
	if err := admission.WriteDocument(directory, server, ca, document); err != nil {
		log.Fatal(err)
	}
}

// stationAPI is the client of Station API, which the machine trusts by the CA
// it was given, once the machine's clock is seen to agree with the server's.
func stationAPI(server, code string) (*http.Client, []byte) {
	ca, err := givenCA()
	if server == "" || code == "" || err != nil {
		log.Fatal("RLARK_SERVER, RLARK_CODE and the CA (/ca.crt, RLARK_CA_FILE or RLARK_CA) are required")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		log.Fatal("/ca.crt holds no certificate")
	}
	client := &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
	}
	checkClock(client, server)
	return client, ca
}

// givenCA is the CA this program was started with: a file, or, in the Job of migrate-node.sh (RLARK_MIGRATE), which has
// none, the environment.
func givenCA() ([]byte, error) {
	if os.Getenv("RLARK_MIGRATE") != "" {
		return []byte(os.Getenv("RLARK_CA")), nil
	}
	return os.ReadFile(cmp.Or(os.Getenv("RLARK_CA_FILE"), "/ca.crt"))
}

// checkClock ends the run on a machine whose clock is off the server's. A wrong
// clock fails later in ways that do not name it: certificates that are "not yet
// valid", a join token that has "expired". The cluster dates its certificates
// five minutes back.
func checkClock(client *http.Client, server string) {
	response, err := client.Get(server + "/healthz")
	if err != nil {
		log.Fatalf("Station API is not reachable at %s: %v", server, err)
	}
	response.Body.Close()
	// A machine its vendor holds joins no cluster: its clock is set when RLark takes it over.
	if os.Getenv("RLARK_HOLDER") == "vendor" {
		return
	}
	at, err := http.ParseTime(response.Header.Get("Date"))
	if err != nil {
		log.Fatalf("Station API's answer at %s has no date to check this machine's clock with: %v", server, err)
	}
	if skew := time.Since(at); skew.Abs() > 4*time.Minute {
		log.Fatalf("this machine's clock is %s off the server's; set the clock and run again", skew.Round(time.Second))
	}
}

// redeem spends the code for the machine's admission. The machine waits as long
// as Station API tells it to (a new site's registry cache takes its time to
// fill), up to an hour, and bears a Station API that cannot answer for two minutes.
func redeem(client *http.Client, server, code, publicKey string) nodeapi.RedeemAnswer {
	began, heard, said := time.Now(), time.Now(), ""
	granted, err := admission.Redeem(context.Background(), client, server, code, publicKey, func(reason string, unanswered error) error {
		if unanswered == nil {
			heard = time.Now()
		}
		if reason != "" && reason != said {
			said = reason
			log.Printf("waiting: %s", said)
		}
		if time.Since(heard) > 2*time.Minute {
			return fmt.Errorf("Station API has not been able to answer for two minutes: %w", unanswered)
		}
		if time.Since(began) > time.Hour {
			return fmt.Errorf("not admitted after an hour: %s", said)
		}
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}
	return granted
}
