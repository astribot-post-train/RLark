package discovery

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"golang.org/x/crypto/ssh"
)

// sshHost is an SSH server that counts every attempt to authenticate to it.
func sshHost(t *testing.T) (port int, fingerprint string, attempts *atomic.Int32) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	attempts = &atomic.Int32{}
	config := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil },
		AuthLogCallback:  func(ssh.ConnMetadata, string, error) { attempts.Add(1) },
	}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				if server, _, _, err := ssh.NewServerConn(conn, config); err == nil {
					_ = server.Close()
				}
				_ = conn.Close()
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, ssh.FingerprintSHA256(signer.PublicKey()), attempts
}

func TestScanReportsTheHostsWithAFactoryKeyAndAsksNoHostToAuthenticate(t *testing.T) {
	robotPort, robotKey, robotAttempts := sshHost(t)
	otherPort, _, otherAttempts := sshHost(t)
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	_ = closed.Close()
	d := siteOf(&tunneldoc.Discovery{Ranges: []string{"127.0.0.1/32"}, Ports: []int{robotPort, otherPort, closedPort}, HostKeys: []string{robotKey}})
	found, err := d.scan(context.Background(), nil, func(string) string { return "48:b0:2d:5c:9a:11" })
	if err != nil {
		t.Fatal(err)
	}
	if want := []nodeapi.Host{{Address: "127.0.0.1", Port: robotPort, MAC: "48:b0:2d:5c:9a:11", HostKey: robotKey,
		HostKeyAlgorithm: ssh.KeyAlgoED25519, Banner: "SSH-2.0-Go"}}; !reflect.DeepEqual(found, want) {
		t.Fatalf("found %+v", found)
	}
	if robotAttempts.Load() != 0 || otherAttempts.Load() != 0 {
		t.Fatalf("attempts to authenticate: %d at the robot, %d at the other host", robotAttempts.Load(), otherAttempts.Load())
	}
	// A host behind a router has no hardware address: it is reported all the same,
	// whereas an address on an attached network without a neighbour entry (such as
	// the hub's own interface address) or listed in own is never reported.
	if found, _ := d.scan(context.Background(), nil, func(string) string { return "" }); len(found) != 1 || found[0].MAC != "" {
		t.Fatalf("a host behind a router: %+v", found)
	}
	if found, _ := d.scan(context.Background(), []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, func(string) string { return "" }); len(found) != 0 {
		t.Fatalf("an attached address without a hardware address was reported: %+v", found)
	}
	if found, _ := d.scan(context.Background(), nil, func(string) string { return "" }, netip.MustParseAddr("127.0.0.1")); len(found) != 0 {
		t.Fatalf("the hub's own address was reported: %+v", found)
	}

	for text, count := range map[string]int{"192.168.31.0/24": 254, "192.168.31.4/30": 2, "192.168.31.7/32": 1} {
		if networks, err := siteOf(&tunneldoc.Discovery{Ranges: []string{text}}).networks(nil); err != nil || len(addresses(networks)) != count {
			t.Fatalf("%s: %d addresses, %v", text, len(addresses(networks)), err)
		}
	}
	if _, err := siteOf(&tunneldoc.Discovery{Ranges: []string{"10.0.0.0/8"}}).networks(nil); err == nil {
		t.Fatal("a range of sixteen million addresses is looked at")
	}
}

func TestAHubLooksOnEveryNetworkItIsAttachedTo(t *testing.T) {
	prefixes := func(texts ...string) []netip.Prefix {
		var all []netip.Prefix
		for _, text := range texts {
			all = append(all, netip.MustParsePrefix(text))
		}
		return all
	}
	// The lab's hub: office wire and Wi-Fi, the robots' home router, a /16
	// looked at only around its own address, and what is not a site network:
	// a public one, link-local, loopback, the tunnel, containers, the cluster.
	attached := attachedOf(map[string][]netip.Prefix{
		"enp5s0":     prefixes("10.11.13.192/22", "fe80::1/64", "169.254.7.1/16"),
		"wlp0s20f3":  prefixes("10.11.106.65/22"),
		"enp6s0":     prefixes("192.168.31.250/24"),
		"eno1":       prefixes("172.20.9.4/16"),
		"enp7s0":     prefixes("36.103.180.181/24"),
		"lo":         prefixes("127.0.0.1/8"),
		"st-wg0":     prefixes("10.254.240.3/32"),
		"docker0":    prefixes("172.17.0.1/16"),
		"br-4f1a":    prefixes("172.18.0.1/16"),
		"cali9a3f":   prefixes("10.244.1.1/32"),
		"cni0":       prefixes("10.244.1.1/24"),
		"flannel.1":  prefixes("10.244.1.0/32"),
		"tunl0":      prefixes("10.244.1.64/32"),
		"kube-ipvs0": prefixes("10.96.0.1/32"),
	})
	if want := prefixes("10.11.12.0/22", "10.11.104.0/22", "172.20.8.0/22", "192.168.31.0/24"); !reflect.DeepEqual(attached, want) {
		t.Fatalf("attached networks %v", attached)
	}
	// A declared range the hub is also on is looked at once.
	networks, err := siteOf(&tunneldoc.Discovery{Ranges: []string{"192.168.31.0/24", "192.168.32.0/24"}}).networks(attached)
	if all := addresses(networks); err != nil || len(all) != 3*1022+2*254 || all[0] != netip.MustParseAddr("10.11.12.1") {
		t.Fatalf("%d addresses from %v, %v", len(all), networks, err)
	}
}

func TestRelayConnectsOnePeerOnlyToTheRangesAndPortsOfTheDocument(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	var dialed atomic.Int32
	go func() {
		for {
			conn, err := echo.Accept()
			if err != nil {
				return
			}
			dialed.Add(1)
			go func() { _, _ = io.Copy(conn, conn); _ = conn.Close() }()
		}
	}()
	port := echo.Addr().(*net.TCPAddr).Port
	// The echo host is on a network the hub is attached to; 127.0.0.5 is in a declared range.
	d := siteOf(&tunneldoc.Discovery{Ranges: []string{"127.0.0.4/30"}, Ports: []int{port}, RelayFrom: "127.0.0.1"})
	relay, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	go func() {
		for {
			conn, err := relay.Accept()
			if err != nil {
				return
			}
			go d.relay(conn, []netip.Prefix{netip.MustParsePrefix("127.0.0.0/30")})
		}
	}()
	// ask names a host to the relay from a peer's address and returns the relay's answer.
	ask := func(from, target string) (string, net.Conn) {
		t.Helper()
		conn, err := (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}}).Dial("tcp", relay.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(conn, target+"\n")
		answer, _ := bufio.NewReader(conn).ReadString('\n')
		return answer, conn
	}
	answer, conn := ask("127.0.0.1", "127.0.0.1:"+strconv.Itoa(port))
	if answer != "ok\n" {
		t.Fatalf("a host of an attached network, asked for by the node the management plane dials from: %q", answer)
	}
	_, _ = io.WriteString(conn, "through\n")
	if line, _ := bufio.NewReader(conn).ReadString('\n'); line != "through\n" {
		t.Fatalf("what came back through the relay: %q", line)
	}
	_ = conn.Close()
	if answer, conn := ask("127.0.0.1", "127.0.0.5:"+strconv.Itoa(port)); answer != "unreachable\n" {
		t.Fatalf("a host of a declared range where nothing listens: %q", answer)
	} else {
		_ = conn.Close()
	}
	for _, target := range []string{"127.0.0.9:" + strconv.Itoa(port), "127.0.0.1:" + strconv.Itoa(port+1), "example.com:22", "10.254.240.1:18443"} {
		if answer, conn := ask("127.0.0.1", target); answer != "refused\n" {
			t.Fatalf("%s: %q", target, answer)
		} else {
			_ = conn.Close()
		}
	}

	// Any other peer of the tunnel is closed without an answer, and nothing is dialed for it.
	before := dialed.Load()
	answer, conn = ask("127.0.0.2", "127.0.0.1:"+strconv.Itoa(port))
	_ = conn.Close()
	if answer != "" || dialed.Load() != before {
		t.Fatalf("another peer: answered %q, %d hosts dialed for it", answer, dialed.Load()-before)
	}
}

func TestGatewayRelayRequiresTokenAndRestrictsTargets(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			conn, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(conn, conn); _ = conn.Close() }()
		}
	}()
	port := echo.Addr().(*net.TCPAddr).Port
	token := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, 32))
	d := siteOf(&tunneldoc.Discovery{Ranges: []string{"127.0.0.0/30"}, Ports: []int{22}, SSHPorts: []int{port}, RelayToken: token})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go d.relay(conn, nil)
		}
	}()

	connect := func(line string) net.Conn {
		t.Helper()
		conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		if _, err := io.WriteString(conn, line+"\n"); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	conn := connect("gateway " + token + " " + target)
	ready := make([]byte, 3)
	if _, err := io.ReadFull(conn, ready); err != nil || string(ready) != "ok\n" {
		t.Fatalf("successful relay handshake: %q %v", ready, err)
	}
	if _, err := io.WriteString(conn, "authorized-data"); err != nil {
		t.Fatal(err)
	}
	answer := make([]byte, len("authorized-data"))
	if _, err := io.ReadFull(conn, answer); err != nil || string(answer) != "authorized-data" {
		t.Fatalf("authenticated relay returned %q, %v", answer, err)
	}
	_ = conn.Close()

	for _, line := range []string{
		"gateway " + strings.Repeat("x", len(token)) + " " + target,
		"gateway " + token + " 127.0.0.5:" + strconv.Itoa(port),
		"gateway " + token + " 127.0.0.1:21",
	} {
		conn := connect(line)
		if _, err := conn.Write([]byte{1}); err == nil {
			_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			var b [1]byte
			if _, err := conn.Read(b[:]); err == nil {
				t.Errorf("failed gateway relay remained open for %q", strings.Split(line, " ")[0])
			}
		}
		_ = conn.Close()
	}
}

// Another document reaches the relay without a new listener; another address or no declaration ends the listener.
func TestTheRelayFollowsTheDocument(t *testing.T) {
	var relay relayService
	follow := func(declared *site, at string) net.Listener {
		t.Helper()
		if err := relay.follow(declared, at); err != nil {
			t.Fatal(err)
		}
		return relay.listener
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target, at := free.Addr().String(), "127.0.0.1:0"
	defer free.Close()
	port := free.Addr().(*net.TCPAddr).Port
	first := follow(siteOf(&tunneldoc.Discovery{RelayFrom: "127.0.0.1"}), at)
	at = first.Addr().String()
	ask := func() string {
		conn, err := net.Dial("tcp", at)
		if err != nil {
			return "closed"
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(conn, target+"\n")
		answer, _ := io.ReadAll(io.LimitReader(conn, 3))
		return string(answer)
	}
	if got := ask(); got != "ref" {
		t.Fatalf("a port the document does not have: %q", got)
	}
	wider := &tunneldoc.Discovery{RelayFrom: "127.0.0.1", Ranges: []string{"127.0.0.0/30"}, Ports: []int{port}}
	if follow(siteOf(wider), at) != first || ask() != "ok\n" {
		t.Fatal("the relay does not serve the later document from the listener it has")
	}
	moved := follow(siteOf(wider), "127.0.0.2:0")
	if moved == first || ask() != "closed" {
		t.Fatal("the relay still listens at the address before")
	}
	if follow(nil, "") != nil {
		t.Fatal("a relay no document declares still listens")
	}
}

func TestReportDiscoveryScanSendsFinalBatchIncludingAnEmptyScan(t *testing.T) {
	for _, size := range []int{0, 257} {
		batches, total := 0, 0
		request := stationAPI(func(_ string, sent stationapi.Request) (stationapi.Answer, error) {
			report := sent.(*nodeapi.DiscoveryReport)
			batches++
			total += len(report.Hosts)
			if report.ScanID != "requested" || report.Final != (total == size) {
				t.Fatalf("unexpected batch: %d of %d, final %v", total, size, report.Final)
			}
			return stationapi.Answer{Status: http.StatusOK}, nil
		})
		err := request.reportHosts("requested", make([]nodeapi.Host, size))
		if err != nil || total != size || batches != max(1, (size+255)/256) {
			t.Fatalf("sent %d hosts in %d batches: %v", total, batches, err)
		}
	}
}

func TestRequestedDiscoveryScanHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	declared := siteOf(&tunneldoc.Discovery{Ranges: []string{"192.168.1.0/24"}, Ports: []int{22}})
	if _, err := declared.scan(ctx, nil, func(string) string { return "" }); err != context.Canceled {
		t.Fatalf("canceled scan returned %v", err)
	}
}

func TestDiscoveryAttemptWaitsForARequestAndRetriesTheReportWithoutProbingAgain(t *testing.T) {
	var attempt scanAttempt
	probes, reports := 0, 0
	pending := false
	probe := func(context.Context) ([]nodeapi.Host, error) {
		probes++
		return []nodeapi.Host{}, nil
	}
	unavailable := errors.New("Station API unavailable")
	request := func(path string, _ stationapi.Request) (stationapi.Answer, error) {
		switch path {
		case "/v1/network/discovery-scan":
			if !pending {
				return stationapi.Answer{Status: http.StatusNoContent}, nil
			}
			body, err := json.Marshal(nodeapi.DiscoveryScan{ID: "one-shot", Deadline: time.Now().Add(time.Minute)})
			return stationapi.Answer{Status: http.StatusOK, Body: body}, err
		case "/v1/network/discovered":
			reports++
			if reports == 1 {
				return stationapi.Answer{}, unavailable
			}
			pending = false
			return stationapi.Answer{Status: http.StatusOK}, nil
		default:
			t.Fatalf("unexpected request to %s", path)
			return stationapi.Answer{}, nil
		}
	}
	if err := attempt.run(request, probe); err != nil || probes != 0 || reports != 0 {
		t.Fatalf("idle polling had side effects: %d probes, %d reports, %v", probes, reports, err)
	}
	pending = true
	if err := attempt.run(request, probe); !errors.Is(err, unavailable) {
		t.Fatalf("wanted transient report failure, got %v", err)
	}
	if err := attempt.run(request, probe); err != nil || probes != 1 || reports != 2 {
		t.Fatalf("retry: %d probes, %d reports, %v", probes, reports, err)
	}
	if err := attempt.run(request, probe); err != nil || probes != 1 || reports != 2 || attempt.id != "" {
		t.Fatalf("idle again: %d probes, %d reports, %v", probes, reports, err)
	}
}
