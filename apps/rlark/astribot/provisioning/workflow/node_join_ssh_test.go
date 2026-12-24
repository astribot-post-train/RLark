package workflow

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func sshTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// serveSSHForJoin is a machine with the host key, until the listener is closed.
func serveSSHForJoin(listener net.Listener, signer ssh.Signer) {
	config := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	config.AddHostKey(signer)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveSSHConnForJoin(conn, config)
		}
	}()
}

func serveSSHConnForJoin(conn net.Conn, config *ssh.ServerConfig) {
	server, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		_ = conn.Close()
		return
	}
	defer func() { _ = server.Close() }()
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		channel, channelRequests, err := incoming.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer func() { _ = channel.Close() }()
			for request := range channelRequests {
				if request.Type == "exec" {
					_ = request.Reply(true, nil)
					_, _ = channel.Write([]byte("joined over relay\n"))
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{Status: 0}))
					_ = channel.CloseWrite()
					return
				}
				_ = request.Reply(true, nil)
			}
		}()
	}
}

func TestNodeJoinDialUsesDirectBeforeRelayAndFallsBackOnlyWhenUnreachable(t *testing.T) {
	signer := sshTestSigner(t)
	key := ssh.FingerprintSHA256(signer.PublicKey())

	direct, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = direct.Close() }()
	serveSSHForJoin(direct, signer)
	relay, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = relay.Close() }()
	called := make(chan struct{}, 1)
	go func() {
		conn, err := relay.Accept()
		if err != nil {
			return
		}
		called <- struct{}{}
		_ = conn.Close()
	}()
	addr := direct.Addr().(*net.TCPAddr)
	connected, _, err := relayGateway(relay.Addr().String()).dialJoinMachine(context.Background(), joinLoginOf(scannedJoin(addr, "root", key, signer.PublicKey().Type())), []byte("login-password"), []byte("sudo-password"))
	if err != nil {
		t.Fatal(err)
	}
	_ = connected.Close()
	select {
	case <-called:
		t.Fatal("relay was called after a successful direct SSH login")
	case <-time.After(100 * time.Millisecond):
	}
}

// relayGateway is a Service whose scanned Machine candidate-1 is relayed by via.
func relayGateway(via string) *Service {
	machineObject := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "Machine",
		"metadata": map[string]interface{}{"name": "candidate-1", "namespace": identity.StationNamespace},
		"spec":     map[string]interface{}{"site": "office"},
		"status":   map[string]interface{}{"entry": map[string]interface{}{"via": via}},
	}}
	station := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{stationresource.MachineGVR: "MachineList"}, machineObject)
	raw := kubefake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "station-relay-token-office", Namespace: "default"}, Data: map[string][]byte{"token": []byte("site-secret-token")}})
	return &Service{kubeClient: clientset.NewSimpleClientset(), rawClient: raw, stationClient: station, provisionDial: provisioning.DialMachine}
}

// scannedJoin is a join of the scanned Machine candidate-1 at addr, pinned to key.
func scannedJoin(addr *net.TCPAddr, user, key, algorithm string) *rlarkv1alpha1.NodeJoin {
	labels := map[string]string{stationv1alpha1.MachineLabel: "candidate-1"}
	annotations := map[string]string{nodeJoinHostKeyAnnotation: key, nodeJoinHostKeyAlgorithmAnnotation: algorithm}
	return &rlarkv1alpha1.NodeJoin{ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: annotations}, Spec: rlarkv1alpha1.NodeJoinSpec{Machine: rlarkv1alpha1.NodeJoinMachine{SSHMachine: rlarkv1alpha1.SSHMachine{Address: addr.IP.String(), Port: int32(addr.Port), User: user}}}}
}

func serveSSHOnConn(conn net.Conn, signer ssh.Signer) {
	config := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	config.AddHostKey(signer)
	server, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		channel, channelRequests, err := incoming.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer func() { _ = channel.Close() }()
			for request := range channelRequests {
				if request.Type == "exec" {
					_ = request.Reply(true, nil)
					_, _ = channel.Write([]byte("joined over relay\n"))
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{Status: 0}))
					_ = channel.CloseWrite()
					return
				}
				_ = request.Reply(true, nil)
			}
		}()
	}
}

// On a machine entered by hand sudo reads the sudo password given, or the login password when none is.
func TestHandEnteredMachineSudoReadsItsOwnPassword(t *testing.T) {
	signer := sshTestSigner(t)
	for given, want := range map[string]string{"sudo-password": "sudo-password", "": "login-password"} {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		read := make(chan string, 1)
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			config := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
				if string(password) != "login-password" {
					return nil, errors.New("refused")
				}
				return nil, nil
			}}
			config.AddHostKey(signer)
			_, channels, requests, err := ssh.NewServerConn(conn, config)
			if err != nil {
				return
			}
			go ssh.DiscardRequests(requests)
			channel, channelRequests, err := (<-channels).Accept()
			if err != nil {
				return
			}
			_ = (<-channelRequests).Reply(true, nil)
			line, _ := bufio.NewReader(channel).ReadString('\n')
			read <- strings.TrimSpace(line)
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{Status: 0}))
			_ = channel.Close()
		}()
		addr := listener.Addr().(*net.TCPAddr)
		join := &rlarkv1alpha1.NodeJoin{Spec: rlarkv1alpha1.NodeJoinSpec{Machine: rlarkv1alpha1.NodeJoinMachine{SSHMachine: rlarkv1alpha1.SSHMachine{Address: addr.IP.String(), Port: int32(addr.Port), User: "ops"}}}}
		connected, _, err := (&Service{provisionDial: provisioning.DialMachine}).dialJoinMachine(context.Background(), joinLoginOf(join), []byte("login-password"), []byte(given))
		if err != nil {
			t.Fatal(err)
		}
		_ = connected.Close()
		if got := <-read; got != want {
			t.Fatalf("sudo password given %q: sudo read %q", given, got)
		}
	}
}

func TestNodeJoinHostKeyMismatchDoesNotFallBack(t *testing.T) {
	signer := sshTestSigner(t)
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = target.Close() }()
	serveSSHForJoin(target, signer)
	relay, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = relay.Close() }()
	called := make(chan struct{}, 1)
	go func() {
		conn, err := relay.Accept()
		if err == nil {
			called <- struct{}{}
			_ = conn.Close()
		}
	}()
	addr := target.Addr().(*net.TCPAddr)
	_, _, err = relayGateway(relay.Addr().String()).dialJoinMachine(context.Background(), joinLoginOf(scannedJoin(addr, "root", "SHA256:wrong", "")), []byte("login"), []byte("sudo"))
	var failure *nodessh.Error
	if !errors.As(err, &failure) || failure.Reason != nodessh.HostKeyChanged {
		t.Fatalf("expected pinned host-key refusal, got %v", err)
	}
	select {
	case <-called:
		t.Fatal("relay was called after a host-key mismatch")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestScannedNodeJoinReadsItsSiteRelayAndRunsCommandsOverIt(t *testing.T) {
	signer := sshTestSigner(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	const relayToken = "site-secret-token" // relayGateway's
	requestLine := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		reader := bufio.NewReaderSize(conn, 1)
		line, _ := reader.ReadString('\n')
		requestLine <- line
		_, _ = io.WriteString(conn, "ok\n")
		serveSSHOnConn(conn, signer)
	}()
	closedTarget, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := closedTarget.Addr().(*net.TCPAddr)
	address, port := target.IP.String(), int32(target.Port)
	_ = closedTarget.Close()
	connected, _, err := relayGateway(listener.Addr().String()).dialJoinMachine(context.Background(), joinLoginOf(scannedJoin(target, "root", ssh.FingerprintSHA256(signer.PublicKey()), signer.PublicKey().Type())), []byte("login-password"), []byte("sudo-password"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connected.Close() }()
	out, err := connected.Run(context.Background(), "echo test", nil, nil)
	if err != nil || !strings.Contains(out, "joined over relay") {
		t.Fatalf("relay command output %q, err %v", out, err)
	}
	if got := <-requestLine; got != "gateway "+relayToken+" "+net.JoinHostPort(address, strconv.Itoa(int(port)))+"\n" {
		t.Fatalf("unexpected relay handshake %q", got)
	}
}

func TestDirectAuthenticationAndSudoFailuresDoNotFallBack(t *testing.T) {
	for _, test := range []struct {
		name           string
		authenticate   bool
		expectedReason string
	}{
		{name: "login rejected", authenticate: false, expectedReason: nodessh.LoginRejected},
		{name: "sudo rejected", authenticate: true, expectedReason: nodessh.SudoPasswordRejected},
	} {
		t.Run(test.name, func(t *testing.T) {
			signer := sshTestSigner(t)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = listener.Close() }()
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				config := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
					if test.authenticate && string(password) == "login" {
						return nil, nil
					}
					return nil, errors.New("authentication refused")
				}}
				config.AddHostKey(signer)
				server, channels, requests, err := ssh.NewServerConn(conn, config)
				if err != nil {
					_ = conn.Close()
					return
				}
				defer func() { _ = server.Close() }()
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					channel, channelRequests, err := incoming.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer func() { _ = channel.Close() }()
						for request := range channelRequests {
							if request.Type == "exec" {
								_ = request.Reply(true, nil)
								_, _ = channel.Write([]byte("Sorry, try again\n"))
								_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{Status: 1}))
								_ = channel.CloseWrite()
								return
							}
							_ = request.Reply(true, nil)
						}
					}()
				}
			}()
			relay, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = relay.Close() }()
			called := make(chan struct{}, 1)
			go func() {
				conn, err := relay.Accept()
				if err == nil {
					called <- struct{}{}
					_ = conn.Close()
				}
			}()
			addr := listener.Addr().(*net.TCPAddr)
			_, _, err = relayGateway(relay.Addr().String()).dialJoinMachine(context.Background(), joinLoginOf(scannedJoin(addr, "ops", ssh.FingerprintSHA256(signer.PublicKey()), signer.PublicKey().Type())), []byte("login"), []byte("wrong-sudo"))
			var failure *nodessh.Error
			if !errors.As(err, &failure) || failure.Reason != test.expectedReason {
				t.Fatalf("expected %s, got %v", test.expectedReason, err)
			}
			if strings.Contains(err.Error(), "site-secret-token") {
				t.Fatal("relay token appeared in the returned error")
			}
			select {
			case <-called:
				t.Fatal("relay was called after authentication or sudo refusal")
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

func TestNodeJoinAnnotationsPersistIntentButNeverCredentials(t *testing.T) {
	annotations := nodeJoinAnnotations(createNodeJoinRequest{MachineType: "Server", MachineModel: "x86-v2", HostKeyAlgorithm: "ssh-ed25519", Labels: map[string]string{"rlark.io/node-category": "server"}}, "SHA256:pinned")
	for key, value := range map[string]string{
		rlarkv1alpha1.NodeJoinModelAnnotation: "x86-v2",
		nodeJoinHostKeyAnnotation:             "SHA256:pinned", nodeJoinHostKeyAlgorithmAnnotation: "ssh-ed25519",
		nodeJoinInstallLabelsAnnotation: `{"rlark.io/node-category":"server"}`,
	} {
		if annotations[key] != value {
			t.Errorf("annotation %s = %q, want %q", key, annotations[key], value)
		}
	}
	for _, value := range annotations {
		if strings.Contains(value, "password") || strings.Contains(value, "token") {
			t.Fatalf("secret-like value stored in annotation %q", value)
		}
	}
}

// A machine entered by hand with the host key it must show is refused when it shows another, before it is given the
// password, and no join of it is recorded.
func TestAHandEnteredMachineMustShowTheHostKeyGiven(t *testing.T) {
	signer := sshTestSigner(t)
	for name, key := range map[string]string{"fingerprint": `"host_key":"SHA256:wrong"`, "algorithm": `"host_key_algorithm":"ssh-ed25519"`} {
		t.Run(name, func(t *testing.T) {
			target, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = target.Close() }()
			serveSSHForJoin(target, signer)
			s := newJoinScene(t, joinNetwork(nil, nil))
			s.g.provisionDial = provisioning.DialMachine
			body := fmt.Sprintf(`{"cluster_id":"cluster-a","address":"127.0.0.1","port":%d,"user":"root","password":"%s","node_name":"box",%s}`,
				target.Addr().(*net.TCPAddr).Port, joinPassword, key)
			code, out := s.call(http.MethodPost, "/station/node-joins", body)
			if code != http.StatusForbidden || out["reason"] != nodessh.HostKeyChanged {
				t.Fatalf("create = %d %v", code, out)
			}
			if joins, _ := s.g.kubeClient.RlinfV1alpha1().NodeJoins().List(t.Context(), metav1.ListOptions{}); len(joins.Items) != 0 {
				t.Fatalf("joins %v", joins.Items)
			}
		})
	}
}
