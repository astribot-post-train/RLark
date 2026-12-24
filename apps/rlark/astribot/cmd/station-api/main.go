package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationapi"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

type options struct {
	kubeConfig                    configs.KubernetesClientConfig
	address, credentialsNamespace string
	certFile, keyFile             string
	gatewayCredentialFile         string
	caFile, bundleFile, addonsDir string
}

func main() {
	o := options{kubeConfig: configs.DefaultKubernetesClientConfig()}
	cmd := &cobra.Command{
		Use:   "station-api",
		Short: "Run the Station identity and observation API",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			if o.address == "" || o.credentialsNamespace == "" || o.certFile == "" || o.keyFile == "" {
				return errors.New("listener, credential namespace and TLS certificate paths are required")
			}
			api, err := newAPI(o)
			if err != nil {
				return err
			}
			return serve(ctx, o, api.Handler())
		},
	}
	o.kubeConfig.SetupFlags(cmd.Flags())
	cmd.Flags().StringVar(&o.address, "addr", ":8443", "HTTPS listener address")
	cmd.Flags().StringVar(&o.credentialsNamespace, "member-credentials-namespace", "station-member-credentials", "namespace containing registered member kubeconfig Secrets")
	cmd.Flags().StringVar(&o.certFile, "tls-cert-file", os.Getenv("STATION_API_TLS_CERT_FILE"), "TLS certificate path mounted into the container")
	cmd.Flags().StringVar(&o.keyFile, "tls-key-file", os.Getenv("STATION_API_TLS_KEY_FILE"), "TLS private key path mounted into the container")
	cmd.Flags().StringVar(&o.gatewayCredentialFile, "gateway-credential-file", "", "Dedicated Gateway network-summary credential file")
	cmd.Flags().StringVar(&o.caFile, "bootstrap-ca-file", "", "CA certificate machines verify this API with, for node admission by one-time code")
	cmd.Flags().StringVar(&o.bundleFile, "bootstrap-bundle-file", "", "Installer served to admitted machines, as the tar it is unpacked from on the machine")
	cmd.Flags().StringVar(&o.addonsDir, "bootstrap-addons-dir", "/var/lib/rlark/addons", "Directory of what the addons publish; a NodeClass's uplink.setup names a file in it")
	for _, flag := range []string{"gateway-credential-file", "bootstrap-ca-file", "bootstrap-bundle-file"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func newAPI(o options) (*stationapi.API, error) {
	config, err := o.kubeConfig.BuildRestConfig()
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
	ca, err := os.ReadFile(o.caFile)
	if err != nil {
		return nil, fmt.Errorf("read the CA of node admission: %w", err)
	}
	registry := stationidentity.NewKubernetesClusterRegistry(management, core, o.credentialsNamespace)
	namespaces := stationapi.KubernetesClusterNamespaceResolver{Client: management}
	enrolled := stationidentity.EnrolledKeys(management)
	documents := stationapi.NewNetworkDocuments(management, enrolled)
	return &stationapi.API{
		Now:                time.Now,
		Registry:           registry,
		Documents:          documents,
		ObservationLimiter: &stationapi.NodeLimiter{Rate: 1, Burst: 5},
		Observations: &stationapi.KubernetesObservationSink{
			Client: management, Namespaces: namespaces, Enrolled: enrolled,
			Admitted: documents.Admitted, Declared: stationidentity.DeclaredNodeKeys(management), Now: time.Now,
		},
		Enrollments:       &stationapi.KubernetesNetworkEnroller{Client: management, Namespaces: namespaces},
		EnrollmentLimiter: &stationapi.NodeLimiter{Rate: 1, Burst: 5},
		Ready: func(readyCtx context.Context) error {
			_, err := management.Resource(stationidentity.RLarkClusterGVR).List(readyCtx, metav1.ListOptions{Limit: 1})
			return err
		},
		Bootstrap: &stationapi.Bootstrap{
			Management: management, Member: registry.MemberClient, ControlPlanes: core.CoreV1().Secrets(stationidentity.ControlPlaneNamespace),
			CA: ca, BundleFile: o.bundleFile, AddonsDir: o.addonsDir, Now: time.Now,
		},
		GatewayCredentialFile: o.gatewayCredentialFile,
		NetworkSummary:        &stationapi.NodeNetworkSummaryReader{Registry: registry, Client: management, Namespaces: namespaces, Now: time.Now},
	}, nil
}

// serve answers until ctx ends and then finishes the requests in flight.
func serve(ctx context.Context, o options, api http.Handler) error {
	server := &http.Server{
		Addr: o.address, Handler: api,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	if err := server.ListenAndServeTLS(o.certFile, o.keyFile); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// Serve returns as soon as Shutdown starts; requests in flight have until it ends.
	<-drained
	return nil
}
