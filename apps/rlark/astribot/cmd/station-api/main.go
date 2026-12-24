package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/httpdrain"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

type options struct {
	kubernetes            configs.KubernetesClientConfig
	address               string
	credentialsNamespace  string
	certFile              string
	keyFile               string
	gatewayCredentialFile string
	bootstrapCAFile       string
	bootstrap             stationidentity.Bootstrap
}

func main() {
	o := options{kubernetes: configs.DefaultKubernetesClientConfig()}
	cmd := &cobra.Command{
		Use:   "station-api",
		Short: "Run the Station identity and observation API",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			return run(ctx, &o)
		},
	}
	o.kubernetes.SetupFlags(cmd.Flags())
	cmd.Flags().StringVar(&o.address, "addr", ":8443", "HTTPS listener address")
	cmd.Flags().StringVar(&o.credentialsNamespace, "member-credentials-namespace", "station-member-credentials",
		"namespace containing registered member kubeconfig Secrets")
	cmd.Flags().StringVar(&o.certFile, "tls-cert-file", os.Getenv("STATION_API_TLS_CERT_FILE"),
		"TLS certificate path mounted into the container")
	cmd.Flags().StringVar(&o.keyFile, "tls-key-file", os.Getenv("STATION_API_TLS_KEY_FILE"),
		"TLS private key path mounted into the container")
	cmd.Flags().StringVar(&o.gatewayCredentialFile, "gateway-credential-file", "",
		"Optional dedicated Gateway network-summary credential file")
	cmd.Flags().StringVar(&o.bootstrapCAFile, "bootstrap-ca-file", "",
		"CA certificate machines verify this API with; enables node admission by one-time code")
	cmd.Flags().StringVar(&o.bootstrap.BundleFile, "bootstrap-bundle-file", "",
		"Installer served to admitted machines, as the tar it is unpacked from on the machine")
	cmd.Flags().StringVar(&o.bootstrap.AddonsDir, "bootstrap-addons-dir", "/var/lib/rlark/addons",
		"Directory of what the addons publish; a NodeClass's uplink.setup names a file in it")
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, o *options) error {
	if o.address == "" || o.credentialsNamespace == "" || o.certFile == "" || o.keyFile == "" {
		return errors.New("listener, credential namespace and TLS certificate paths are required")
	}
	api, err := newAPI(o)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr: o.address, Handler: api,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return httpdrain.Serve(ctx, server, 10*time.Second, func() error { return server.ListenAndServeTLS(o.certFile, o.keyFile) })
}

func newAPI(o *options) (*stationidentity.API, error) {
	config, err := o.kubernetes.BuildRestConfig()
	if err != nil {
		return nil, fmt.Errorf("load management API credentials: %w", err)
	}
	config.Timeout = 10 * time.Second
	management, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create management API client: %w", err)
	}
	core, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create management core API client: %w", err)
	}
	registry := stationidentity.NewKubernetesClusterRegistry(management, core, o.credentialsNamespace)
	namespaces := stationidentity.KubernetesClusterNamespaceResolver{Client: management}
	enrolled := stationidentity.EnrolledKeys(management)
	documents := stationidentity.NewNetworkDocuments(management, enrolled)
	api := &stationidentity.API{
		Registry:           registry,
		Documents:          documents,
		ObservationLimiter: &stationidentity.NodeLimiter{Rate: 1, Burst: 5},
		Observations: &stationidentity.KubernetesObservationSink{
			Client: management, Namespaces: namespaces, Enrolled: enrolled,
			Admitted: documents.Admitted, Declared: stationidentity.DeclaredNodeKeys(management),
		},
		Enrollments:       &stationidentity.KubernetesNetworkEnroller{Client: management, Namespaces: namespaces},
		EnrollmentLimiter: &stationidentity.NodeLimiter{Rate: 1, Burst: 5},
		Ready: func(ctx context.Context) error {
			_, err := management.Resource(rlark.GroupVersion.WithResource("clusters")).List(ctx, metav1.ListOptions{Limit: 1})
			return err
		},
	}
	if o.bootstrapCAFile != "" {
		if o.bootstrap.BundleFile == "" {
			return nil, errors.New("node admission (--bootstrap-ca-file) needs the installer bundle (--bootstrap-bundle-file)")
		}
		ca, err := os.ReadFile(o.bootstrapCAFile)
		if err != nil {
			return nil, fmt.Errorf("read the CA of node admission: %w", err)
		}
		api.Bootstrap = &o.bootstrap
		api.Bootstrap.CA, api.Bootstrap.Management, api.Bootstrap.Member = ca, management, registry.MemberClient
		api.Bootstrap.ControlPlanes = core.CoreV1().Secrets(stationidentity.ControlPlaneNamespace)
	}
	if o.gatewayCredentialFile != "" {
		api.NetworkSummary = &stationidentity.NodeNetworkSummaryReader{Registry: registry, Client: management, Namespaces: namespaces}
		api.GatewayCredential = func() ([]byte, error) {
			token, err := os.ReadFile(o.gatewayCredentialFile)
			return bytes.TrimSpace(token), err
		}
	}
	return api, nil
}
