package containernode

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	statsv1alpha1 "k8s.io/kubelet/pkg/apis/stats/v1alpha1"
	utilexec "k8s.io/utils/exec"
)

type fakePods struct {
	log  string
	spec containerSpec
}

func (f fakePods) logFile(namespace, name, container string, previous bool) (string, error) {
	if name != "trainer" {
		return "", fmt.Errorf("pod %s/%s not found", namespace, name)
	}
	return f.log, nil
}

func (f fakePods) container(namespace, name, container string) (containerSpec, error) {
	return f.spec, nil
}

// issue signs a certificate for subject with parent (self-signed when nil).
func issue(t *testing.T, subject pkix.Name, parent *tls.Certificate) tls.Certificate {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: subject,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: parent == nil, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
	signer, signerKey := template, any(key)
	if parent != nil {
		signer, signerKey = parent.Leaf, parent.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, template, signer, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// startServer serves the kubelet API on a free port and returns its URL and
// the cluster CA that signs client certificates.
func startServer(t *testing.T, cfg Config, p podFiles) (string, tls.Certificate) {
	ca := issue(t, pkix.Name{CommonName: "kubernetes"}, nil)
	pool := x509.NewCertPool()
	pool.AddCert(ca.Leaf)
	serving := issue(t, pkix.Name{CommonName: "node"}, nil)
	c := &cluster{serving: &tls.Config{Certificates: []tls.Certificate{serving}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}}

	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	cfg.KubeletPort = listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	cfg.NodeName, cfg.WorkDirectory = "node-1", t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- serve(ctx, cfg, c, p) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	address := fmt.Sprintf("https://127.0.0.1:%d", cfg.KubeletPort)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if connection, err := net.Dial("tcp", address[len("https://"):]); err == nil {
			connection.Close()
			break
		}
	}
	return address, ca
}

func client(certificate tls.Certificate) *http.Client {
	return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, Certificates: []tls.Certificate{certificate}}}}
}

func TestServerAllowsOnlyAPIServerAndAdministrators(t *testing.T) {
	address, ca := startServer(t, Config{}, fakePods{})
	for _, test := range []struct {
		subject pkix.Name
		allowed bool
	}{
		{pkix.Name{CommonName: "kube-apiserver-kubelet-client"}, true},
		{pkix.Name{CommonName: "admin", Organization: []string{"kubeadm:cluster-admins"}}, true},
		{pkix.Name{CommonName: "root", Organization: []string{"system:masters"}}, true},
		{pkix.Name{CommonName: "system:node:other", Organization: []string{"system:nodes"}}, false},
	} {
		response, err := client(issue(t, test.subject, &ca)).Get(address + "/healthz")
		if allowed := err == nil && response.StatusCode == http.StatusOK; allowed != test.allowed {
			t.Errorf("%v: allowed = %v (%v), want %v", test.subject, allowed, err, test.allowed)
		}
	}
	// Certificates of another CA are refused whatever their subject.
	other := issue(t, pkix.Name{CommonName: "other CA"}, nil)
	if _, err := client(issue(t, pkix.Name{CommonName: "kube-apiserver-kubelet-client"}, &other)).Get(address + "/healthz"); err == nil {
		t.Error("a client of another CA was let in")
	}
}

func TestServerLogsAndStats(t *testing.T) {
	log := t.TempDir() + "/0.log"
	now := time.Now().Format(time.RFC3339Nano)
	os.WriteFile(log, []byte(now+" stdout F one\n"+now+" stdout F two\n"), 0o644)
	address, ca := startServer(t, Config{}, fakePods{log: log})
	kubelet := client(issue(t, pkix.Name{CommonName: "kube-apiserver-kubelet-client"}, &ca))

	response, err := kubelet.Get(address + "/containerLogs/default/trainer/main?tailLines=1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	if string(body) != "two\n" {
		t.Fatalf("logs = %q", body)
	}
	if response, _ := kubelet.Get(address + "/containerLogs/default/missing/main"); response.StatusCode != 404 {
		t.Fatalf("logs of a missing pod: %s", response.Status)
	}

	response, err = kubelet.Get(address + "/stats/summary")
	if err != nil {
		t.Fatal(err)
	}
	var summary statsv1alpha1.Summary
	if err := json.NewDecoder(response.Body).Decode(&summary); err != nil {
		t.Fatal(err)
	}
	fs := summary.Node.Fs
	if summary.Node.NodeName != "node-1" || *fs.CapacityBytes == 0 || *fs.UsedBytes > *fs.CapacityBytes || summary.Node.Runtime.ImageFs == nil {
		t.Fatalf("summary = %+v", summary.Node)
	}
}

func TestServerExec(t *testing.T) {
	spec := testSpec(t, "")
	address, ca := startServer(t, fakeProot(t), fakePods{spec: spec})
	apiServer := issue(t, pkix.Name{CommonName: "kube-apiserver-kubelet-client"}, &ca)
	keyDER, _ := x509.MarshalECPrivateKey(apiServer.PrivateKey.(*ecdsa.PrivateKey))
	config := &rest.Config{Host: address, TLSClientConfig: rest.TLSClientConfig{Insecure: true,
		CertData: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: apiServer.Certificate[0]}),
		KeyData:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})}}
	run := func(script string, stdin string, tty bool) (string, string, error) {
		query := url.Values{"command": {"sh", "-c", script}, "output": {"1"}}
		if !tty {
			query.Set("error", "1")
		} else {
			query.Set("tty", "1")
		}
		if stdin != "" {
			query.Set("input", "1")
		}
		executor, err := remotecommand.NewSPDYExecutor(config, "POST", &url.URL{Scheme: "https", Host: address[len("https://"):],
			Path: "/exec/default/trainer/main", RawQuery: query.Encode()})
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		options := remotecommand.StreamOptions{Stdout: &stdout, Tty: tty}
		if !tty {
			options.Stderr = &stderr
		}
		if stdin != "" {
			options.Stdin = strings.NewReader(stdin)
		}
		err = executor.StreamWithContext(context.Background(), options)
		return stdout.String(), stderr.String(), err
	}

	stdout, stderr, err := run(`read line; echo "got $line $RLARK_CONTAINER_NODE_ID"; echo bad >&2`, "hello\n", false)
	if err != nil || stdout != "got hello "+spec.Marker+"\n" || stderr != "bad\n" {
		t.Fatalf("exec: stdout %q, stderr %q, %v", stdout, stderr, err)
	}
	_, _, err = run("exit 3", "", false)
	var exit utilexec.ExitError
	if !errors.As(err, &exit) || exit.ExitStatus() != 3 {
		t.Fatalf("exit 3 gave %v", err)
	}
	// The client's stdin stays open after the command, which leaves a process holding its stdout.
	open, closeInput := io.Pipe()
	defer closeInput.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	query := url.Values{"command": {"sh", "-c", "sleep 5 & echo done"}, "input": {"1"}, "output": {"1"}}
	executor, err := remotecommand.NewSPDYExecutor(config, "POST", &url.URL{Scheme: "https", Host: address[len("https://"):],
		Path: "/exec/default/trainer/main", RawQuery: query.Encode()})
	if err != nil {
		t.Fatal(err)
	}
	var left bytes.Buffer
	if err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: open, Stdout: &left}); err != nil || left.String() != "done\n" {
		t.Fatalf("exec with stdin left open: %q, %v", left.String(), err)
	}
	stdout, _, err = run("tty >/dev/null && echo on a terminal", "", true)
	if err != nil || !strings.Contains(stdout, "on a terminal") {
		t.Fatalf("tty exec: %q, %v", stdout, err)
	}
}
