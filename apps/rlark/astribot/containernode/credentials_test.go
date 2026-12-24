package containernode

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	certificatesv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// apiServer is enough of a cluster's API for a TLS bootstrap: anonymous
// cluster-info, CSRs signed and approved at once for the join token, and the
// subject of the client certificate every other request came with.
type apiServer struct {
	*httptest.Server
	caKey  *ecdsa.PrivateKey
	caCert *x509.Certificate
	hash   string
	extra  []byte // another CA certificate served in cluster-info's bundle

	mu       sync.Mutex
	csrs     int
	subjects []string
}

func certificateFor(t *testing.T, template *x509.Certificate, public any, parent *x509.Certificate, key *ecdsa.PrivateKey) *x509.Certificate {
	template.SerialNumber, template.NotBefore, template.NotAfter = big.NewInt(time.Now().UnixNano()), time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour)
	if parent == nil {
		parent = template
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, public, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, _ := x509.ParseCertificate(der)
	return certificate
}

func newAPIServer(t *testing.T) *apiServer {
	a := &apiServer{}
	a.caKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	a.caCert = certificateFor(t, &x509.Certificate{Subject: pkix.Name{CommonName: "kubernetes"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}, &a.caKey.PublicKey, nil, a.caKey)
	sum := sha256.Sum256(a.caCert.RawSubjectPublicKeyInfo)
	a.hash = "sha256:" + hex.EncodeToString(sum[:])
	serverKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	serverCert := certificateFor(t, &x509.Certificate{IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}},
		&serverKey.PublicKey, a.caCert, a.caKey)
	pool := x509.NewCertPool()
	pool.AddCert(a.caCert)

	var signed *certificatesv1.CertificateSigningRequest
	a.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if len(r.TLS.PeerCertificates) > 0 {
			a.subjects = append(a.subjects, r.TLS.PeerCertificates[0].Subject.CommonName)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/namespaces/kube-public/configmaps/cluster-info":
			kubeconfig, _ := clientcmd.Write(clientcmdapi.Config{Clusters: map[string]*clientcmdapi.Cluster{"": {Server: a.URL,
				CertificateAuthorityData: append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.caCert.Raw}), a.extra...)}}})
			_ = json.NewEncoder(w).Encode(corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cluster-info"}, Data: map[string]string{"kubeconfig": string(kubeconfig)}})
		case r.URL.Path == "/apis/certificates.k8s.io/v1/certificatesigningrequests" && r.Method == http.MethodPost:
			if r.Header.Get("Authorization") != "Bearer abc.def" {
				t.Errorf("CSR without the join token: %q", r.Header.Get("Authorization"))
			}
			// client-go may send protobuf.
			body, _ := io.ReadAll(r.Body)
			var csr certificatesv1.CertificateSigningRequest
			if _, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, &csr); err != nil {
				t.Errorf("CSR body: %v", err)
			}
			block, _ := pem.Decode(csr.Spec.Request)
			request, err := x509.ParseCertificateRequest(block.Bytes)
			if err != nil || csr.Spec.SignerName != certificatesv1.KubeAPIServerClientKubeletSignerName {
				t.Errorf("CSR %v %s", err, csr.Spec.SignerName)
			}
			issued := certificateFor(t, &x509.Certificate{Subject: request.Subject, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, request.PublicKey, a.caCert, a.caKey)
			a.csrs++
			csr.Name, csr.UID = "csr-1", "uid-1"
			csr.Status = certificatesv1.CertificateSigningRequestStatus{
				Conditions:  []certificatesv1.CertificateSigningRequestCondition{{Type: certificatesv1.CertificateApproved, Status: corev1.ConditionTrue}},
				Certificate: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issued.Raw}),
			}
			signed = &csr
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(csr)
		case r.URL.Path == "/apis/certificates.k8s.io/v1/certificatesigningrequests" && r.URL.Query().Get("watch") == "":
			_ = json.NewEncoder(w).Encode(certificatesv1.CertificateSigningRequestList{ListMeta: metav1.ListMeta{ResourceVersion: "1"}, Items: []certificatesv1.CertificateSigningRequest{*signed}})
		case r.URL.Path == "/apis/certificates.k8s.io/v1/certificatesigningrequests":
			// A watch (client-go streams the initial list as one): the CSR, the end of the initial events.
			signed.TypeMeta = metav1.TypeMeta{APIVersion: "certificates.k8s.io/v1", Kind: "CertificateSigningRequest"}
			signed.ResourceVersion = "1"
			end := certificatesv1.CertificateSigningRequest{TypeMeta: signed.TypeMeta,
				ObjectMeta: metav1.ObjectMeta{ResourceVersion: "1", Annotations: map[string]string{metav1.InitialEventsAnnotationKey: "true"}}}
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "ADDED", "object": signed})
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "BOOKMARK", "object": end})
			w.(http.Flusher).Flush()
			a.mu.Unlock()
			<-r.Context().Done()
			a.mu.Lock()
		default:
			_ = json.NewEncoder(w).Encode(corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gpu-1"}})
		}
	}))
	a.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{serverCert.Raw}, PrivateKey: serverKey}},
		ClientCAs: pool, ClientAuth: tls.VerifyClientCertIfGiven}
	a.StartTLS()
	t.Cleanup(a.Close)
	return a
}

func joinedTo(a *apiServer, hash string) nodeapi.AdmittedNode {
	var joined nodeapi.AdmittedNode
	joined.Join.APIServer, joined.Join.Token, joined.Join.CACertHash = strings.TrimPrefix(a.URL, "https://"), "abc.def", hash
	return joined
}

func TestConnectBootstrapsTheNodeCredentialOnce(t *testing.T) {
	a := newAPIServer(t)
	cfg := Config{NodeName: "gpu-1", StateDirectory: t.TempDir()}
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		c, err := connect(ctx, cfg, joinedTo(a, a.hash))
		if err != nil {
			t.Fatal(err)
		}
		a.mu.Lock()
		a.subjects = nil
		a.mu.Unlock()
		if _, err := c.client.CoreV1().Nodes().Get(ctx, "gpu-1", metav1.GetOptions{}); err != nil {
			t.Fatal(err)
		}
		a.mu.Lock()
		if len(a.subjects) != 1 || a.subjects[0] != "system:node:gpu-1" {
			t.Errorf("requests came as %v", a.subjects)
		}
		a.mu.Unlock()
		if c.apiServer != strings.TrimPrefix(a.URL, "https://") || len(c.serving.Certificates) != 1 || c.serving.ClientCAs == nil || c.recorder == nil {
			t.Errorf("cluster %+v", c)
		}
		cancel()
	}
	// The second start found the credential it kept, and the same serving certificate.
	if a.csrs != 1 {
		t.Errorf("%d CSRs", a.csrs)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDirectory, "pki/kubelet.crt")); err != nil {
		t.Error(err)
	}
}

func TestConnectRefusesAnotherCA(t *testing.T) {
	a := newAPIServer(t)
	_, err := connect(context.Background(), Config{NodeName: "gpu-1", StateDirectory: t.TempDir()}, joinedTo(a, "sha256:00"))
	if err == nil || !strings.Contains(err.Error(), "pins") {
		t.Fatalf("connect: %v", err)
	}
	if a.csrs != 0 {
		t.Error("asked for a certificate from an unpinned CA")
	}
}

func TestConnectTrustsOnlyThePinnedCertificateOfTheBundle(t *testing.T) {
	a := newAPIServer(t)
	otherKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other := certificateFor(t, &x509.Certificate{Subject: pkix.Name{CommonName: "other"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}, &otherKey.PublicKey, nil, otherKey)
	a.extra = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: other.Raw})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := connect(ctx, Config{NodeName: "gpu-1", StateDirectory: t.TempDir()}, joinedTo(a, a.hash))
	if err != nil {
		t.Fatal(err)
	}
	client := certificateFor(t, &x509.Certificate{Subject: pkix.Name{Organization: []string{"system:masters"}},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, &otherKey.PublicKey, other, otherKey)
	if _, err := client.Verify(x509.VerifyOptions{Roots: c.serving.ClientCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err == nil {
		t.Fatal("the kubelet API trusts a CA the join does not pin")
	}
}
