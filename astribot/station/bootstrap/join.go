package main

import (
	"bytes"
	"cmp"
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
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

// answer is what Station API admits a machine with.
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
func controlPlaneSettings(granted answer) []string {
	return []string{
		"CONTROL_PLANE_NAME=" + granted.ControlPlane.Name,
		"POD_SUBNET=" + granted.ControlPlane.PodSubnet,
		"SERVICE_SUBNET=" + granted.ControlPlane.ServiceSubnet,
		"WORKLOADS=yes",
	}
}

// workerSettings are the parameters of install.sh.
func workerSettings(granted answer, tunnel string) []string {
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

// storeDocument leaves on the machine the document it was admitted with, and
// where the tunnel service asks for the one of now, with the machine's key and
// before any pod of it runs (station-gateway, document.go). The keeper in the
// node's pod keeps the same two files.
func storeDocument(server string, ca, document []byte) {
	pointer, _ := json.Marshal(struct {
		URL string `json:"url"`
		CA  string `json:"ca"`
	}{server, "ca.crt"})
	if err := os.MkdirAll("/etc/rlark/station", 0755); err != nil {
		log.Fatal(err)
	}
	for name, data := range map[string][]byte{
		stage + "/ca.crt":                     ca,
		"/etc/rlark/station/bootstrap.json":   document,
		"/etc/rlark/station/ca.crt":           ca,
		"/etc/rlark/station/station-api.json": append(pointer, '\n'),
	} {
		if err := os.WriteFile(name, data, 0644); err != nil {
			log.Fatal(err)
		}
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
	at, err := http.ParseTime(response.Header.Get("Date"))
	// A machine its vendor holds joins no cluster: its clock is set when RLark takes it over.
	if err != nil || os.Getenv("RLARK_HOLDER") == "vendor" {
		return
	}
	if skew := time.Since(at); skew.Abs() > 4*time.Minute {
		log.Fatalf("this machine's clock is %s off the server's; set the clock and run again", skew.Round(time.Second))
	}
}

// redeem spends the code for the machine's admission. Station API says what
// the machine waits for (the controller; the site's registry cache being
// filled, which takes its time on a new site), and the machine waits as long
// as it is told, up to an hour. A 503 (the management plane, or the machine's
// cluster, does not answer) or 429 (too many wrong codes) is borne for two
// minutes, like no answer at all.
func redeem(client *http.Client, server, code, publicKey string) answer {
	request, _ := json.Marshal(map[string]string{"code": code, "public_key": publicKey})
	began, heard, waitsFor := time.Now(), time.Now(), ""
	for ; ; time.Sleep(2 * time.Second) {
		given, err := askAdmission(client, server, request)
		if given.State == "ready" {
			return given
		}
		if err == nil {
			heard = time.Now()
		}
		if given.Reason != "" && given.Reason != waitsFor {
			waitsFor = given.Reason
			log.Printf("waiting: %s", waitsFor)
		}
		if time.Since(heard) > 2*time.Minute {
			log.Fatalf("Station API has not been able to answer for two minutes: %v", err)
		}
		if time.Since(began) > time.Hour {
			log.Fatalf("not admitted after an hour: %s", waitsFor)
		}
	}
}

// askAdmission asks Station API once. The answer is the admission or what the
// machine waits for (Reason), with an error when Station API could not say; a
// code that is refused ends the run.
func askAdmission(client *http.Client, server string, request []byte) (answer, error) {
	response, err := client.Post(server+"/v1/bootstrap/redeem", "application/json", bytes.NewReader(request))
	if err != nil {
		return answer{}, err
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	var given answer
	_ = json.Unmarshal(body, &given)
	switch status := response.StatusCode; {
	case given.State == "ready" || status == http.StatusAccepted:
		return given, nil
	case status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests:
		given.Reason = fmt.Sprintf("Station API answers %d: %s", status, bytes.TrimSpace(body))
	default:
		log.Fatalf("the code was refused (%d): %s", status, body)
	}
	return given, errors.New(given.Reason)
}
