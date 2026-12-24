package containernode

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	certificatesv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/record"
	certutil "k8s.io/client-go/util/cert"
	"k8s.io/client-go/util/certificate"
)

// cluster is the node's side of its cluster: the API as the node
// (system:node:<name>, rotated like a kubelet's) and what the node's own API
// serves with.
type cluster struct {
	client    kubernetes.Interface
	apiServer string // host:port: the API as the node reaches it, also for its pods (no kube-proxy here)
	// serving holds the self-signed serving certificate and requires client
	// certificates of the cluster's CA; which subjects may call is the server's.
	serving  *tls.Config
	recorder record.EventRecorder
}

// connect makes the node a client of its cluster the way kubeadm join and the
// kubelet's TLS bootstrap do: the CA comes from kube-public/cluster-info, read
// unverified, so only the one certificate whose key the join pins is trusted;
// the join token asks for the node's client certificate once, which then
// renews itself.
func connect(ctx context.Context, cfg Config, joined nodeapi.AdmittedNode) (*cluster, error) {
	host := "https://" + joined.Join.APIServer
	authority, err := pinnedCA(ctx, joined)
	if err != nil {
		return nil, err
	}
	caData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: authority.Raw})

	pki := filepath.Join(cfg.StateDirectory, "pki")
	if err := os.MkdirAll(pki, 0700); err != nil {
		return nil, err
	}
	// The store keeps the pair in one file and swaps it on renewal; client-go
	// reloads a certificate given as files, so the client follows the renewal.
	current := filepath.Join(pki, "kubelet-client-current.pem")
	// A kubelet's API rates: one node runs many pods' tokens, volumes and statuses.
	config := &rest.Config{Host: host, UserAgent: "rlark-container-node", QPS: 50, Burst: 100,
		TLSClientConfig: rest.TLSClientConfig{CAData: caData, CertFile: current, KeyFile: current}}
	bootstrap := &rest.Config{Host: host, UserAgent: "rlark-container-node", BearerToken: joined.Join.Token,
		TLSClientConfig: rest.TLSClientConfig{CAData: caData}}
	if err := keepClientCertificate(ctx, pki, cfg.NodeName, bootstrap, config); err != nil {
		return nil, err
	}
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}

	serving, err := servingCertificate(pki, cfg.NodeName)
	if err != nil {
		return nil, err
	}
	ca := x509.NewCertPool()
	ca.AddCert(authority)

	broadcaster := record.NewBroadcaster(record.WithContext(ctx))
	broadcaster.StartRecordingToSink(&typedcorev1.EventSinkImpl{Interface: client.CoreV1().Events("")})
	return &cluster{
		client: client, apiServer: joined.Join.APIServer,
		serving: &tls.Config{
			Certificates: []tls.Certificate{serving},
			ClientCAs:    ca,
			ClientAuth:   tls.RequireAndVerifyClientCert,
			MinVersion:   tls.VersionTLS12,
		},
		recorder: broadcaster.NewRecorder(scheme.Scheme, corev1.EventSource{Component: "kubelet", Host: cfg.NodeName}),
	}, nil
}

// keepClientCertificate asks for the node's client certificate with bootstrap
// when pki holds none, waits for it, and renews it with config until ctx ends.
func keepClientCertificate(ctx context.Context, pki, nodeName string, bootstrap, config *rest.Config) error {
	store, err := certificate.NewFileStore("kubelet-client", pki, pki, "", "")
	if err != nil {
		return err
	}
	manager, err := certificate.NewManager(&certificate.Config{
		ClientsetFn: func(current *tls.Certificate) (kubernetes.Interface, error) {
			if current == nil {
				return kubernetes.NewForConfig(bootstrap)
			}
			return kubernetes.NewForConfig(config)
		},
		Template: &x509.CertificateRequest{
			Subject: pkix.Name{CommonName: "system:node:" + nodeName, Organization: []string{"system:nodes"}},
		},
		SignerName:       certificatesv1.KubeAPIServerClientKubeletSignerName,
		GetUsages:        certificate.DefaultKubeletClientGetUsages,
		CertificateStore: store,
		Name:             "kubelet-client",
	})
	if err != nil {
		return err
	}
	manager.Start()
	context.AfterFunc(ctx, manager.Stop)
	issued := func(context.Context) (bool, error) { return manager.Current() != nil, nil }
	if err := wait.PollUntilContextCancel(ctx, time.Second, true, issued); err != nil {
		return fmt.Errorf("no client certificate for node %s (the CSR is approved for a fresh join token): %w", nodeName, err)
	}
	return nil
}

// pinnedCA takes from the cluster's CAs only the certificate whose key the join pins.
func pinnedCA(ctx context.Context, joined nodeapi.AdmittedNode) (*x509.Certificate, error) {
	info, err := clusterInfo(ctx, joined.Join.APIServer)
	if err != nil {
		return nil, err
	}
	kubeconfig, err := clientcmd.Load([]byte(info.Data["kubeconfig"]))
	if err != nil {
		return nil, fmt.Errorf("kube-public/cluster-info: %w", err)
	}
	var authorities []*x509.Certificate
	for _, entry := range kubeconfig.Clusters {
		certificates, err := certutil.ParseCertsPEM(entry.CertificateAuthorityData)
		if err != nil {
			return nil, fmt.Errorf("the CA of kube-public/cluster-info: %w", err)
		}
		authorities = append(authorities, certificates...)
	}
	i := slices.IndexFunc(authorities, func(authority *x509.Certificate) bool {
		sum := sha256.Sum256(authority.RawSubjectPublicKeyInfo)
		return "sha256:"+hex.EncodeToString(sum[:]) == joined.Join.CACertHash
	})
	if i < 0 {
		return nil, fmt.Errorf("the CA of kube-public/cluster-info at %s is not the one the join pins (%s)",
			joined.Join.APIServer, joined.Join.CACertHash)
	}
	return authorities[i], nil
}

// clusterInfo reads kube-public/cluster-info, unverified, until the API server answers.
func clusterInfo(ctx context.Context, apiServer string) (info *corev1.ConfigMap, err error) {
	config := &rest.Config{Host: "https://" + apiServer, TLSClientConfig: rest.TLSClientConfig{Insecure: true}}
	anonymous, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	err = wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		var getErr error
		if info, getErr = anonymous.CoreV1().ConfigMaps("kube-public").Get(ctx, "cluster-info", metav1.GetOptions{}); getErr != nil {
			slog.Warn("read kube-public/cluster-info", "apiServer", apiServer, "error", getErr)
		}
		return getErr == nil, nil
	})
	return info, err
}

// servingCertificate is the node API's certificate, self-signed like a kubeadm
// kubelet's: the API server does not verify it.
func servingCertificate(pki, nodeName string) (tls.Certificate, error) {
	certFile, keyFile := filepath.Join(pki, "kubelet.crt"), filepath.Join(pki, "kubelet.key")
	if _, err := os.Stat(certFile); err != nil {
		certPEM, keyPEM, err := certutil.GenerateSelfSignedCertKey(nodeName, nil, nil)
		if err != nil {
			return tls.Certificate{}, err
		}
		if err := os.WriteFile(keyFile, keyPEM, 0600); err != nil {
			return tls.Certificate{}, err
		}
		if err := os.WriteFile(certFile, certPEM, 0644); err != nil {
			return tls.Certificate{}, err
		}
	}
	return tls.LoadX509KeyPair(certFile, keyFile)
}
