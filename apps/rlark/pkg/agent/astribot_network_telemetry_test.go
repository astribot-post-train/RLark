package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

func TestNetworkTelemetryDisabledByDefault(t *testing.T) {
	config := DefaultConfig()
	flags := pflag.NewFlagSet("agent", pflag.ContinueOnError)
	config.SetupFlags(flags)
	require.NoError(t, flags.Parse([]string{"--mode=node"}))
	require.True(t, config.HasNode())
	require.Empty(t, config.NetworkTelemetryConfig)
}

func TestNetworkTelemetryRetriesOriginalBatchAfterMTLSDisconnect(t *testing.T) {
	source := observability.NodeRef{ClusterID: "cluster-a", Name: "source", UID: "source-uid"}
	directTarget := observability.NodeRef{ClusterID: "cluster-a", Name: "target", UID: "direct-uid"}
	relayTarget := observability.NodeRef{ClusterID: "cluster-b", Name: "target", UID: "relay-uid"}
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	identity, err := cert.Sign(ca, "x509", map[string]string{
		apis.MetaCertRole:             observability.CertificateRole,
		observability.CertMetaCluster: source.ClusterID,
		observability.CertMetaNode:    source.Name,
		observability.CertMetaNodeUID: source.UID,
	})
	require.NoError(t, err)

	type requestAttempt struct {
		method, path, contentType string
		verifiedIdentity          bool
		body                      []byte
		err                       error
	}
	var requests atomic.Int32
	attempts := make(chan requestAttempt, 3)
	endpoint := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := requestAttempt{
			method: r.Method, path: r.URL.Path, contentType: r.Header.Get("Content-Type"),
			verifiedIdentity: r.TLS != nil && len(r.TLS.VerifiedChains) > 0 &&
				identity.Cert.Equal(r.TLS.VerifiedChains[0][0]),
		}
		attempt.body, attempt.err = io.ReadAll(r.Body)
		if requests.Add(1) == 2 {
			// Drop the connection after receiving the body, before acknowledging it.
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				err = conn.Close()
			}
			attempt.err = errors.Join(attempt.err, err)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
		select {
		case attempts <- attempt:
		default:
		}
	}))
	clientCAs := x509.NewCertPool()
	clientCAs.AddCert(ca.Cert)
	endpoint.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clientCAs, MinVersion: tls.VersionTLS12}
	endpoint.StartTLS()
	t.Cleanup(endpoint.Close)

	dir := t.TempDir()
	writeFile := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, data, 0600))
		return path
	}
	writeFile("telemetry.crt", identity.CertPEM)
	writeFile("telemetry.key", identity.KeyPEM)
	options, err := json.Marshal(networkTelemetryConfig{
		Source: source, Certificate: "telemetry.crt", Key: "telemetry.key",
		Destinations: []telemetryDestination{
			{Namespace: "agents-a", Node: directTarget, Transport: observability.DirectTCP},
			{Namespace: "agents-b", Node: relayTarget, Transport: observability.SSHRelay},
		},
	})
	require.NoError(t, err)

	config := DefaultConfig()
	config.Mode = "node"
	config.NodeName = source.Name
	config.NetworkTelemetryConfig = writeFile("telemetry.json", options)
	config.ClientConfig.CAPath = writeFile("server.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: endpoint.Certificate().Raw}))
	config.ClientConfig.ServerAddress = endpoint.URL
	config.ClientConfig.ServerHostname = ""
	config.ClientConfig.ServerNamespace = "agents-a"
	config.RLarkServerSSHAddress = "relay.example:22"

	telemetry, err := config.buildNetworkTelemetry()
	require.NoError(t, err)
	collector, send := telemetry.collector, telemetry.send
	direct := collector.Observer(observability.Route{Namespace: "agents-a", Node: directTarget.Name, Transport: observability.DirectTCP, ID: "direct"})
	relay := collector.Observer(observability.Route{Namespace: "agents-b", Node: relayTarget.Name, Transport: observability.SSHRelay, ID: observability.SSHRouteID(config.RLarkServerSSHAddress)})
	require.NotNil(t, direct)
	require.NotNil(t, relay)
	direct(true, 123)
	direct(false, 21)
	relay(false, 45)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	deliveryErrors := make(chan error, 1)
	delivered := make(chan struct{})
	var successfulSends atomic.Int32
	go func() {
		defer close(delivered)
		collector.Run(ctx, func(ctx context.Context, batch observability.Batch) (time.Duration, error) {
			retryAfter, err := send(ctx, batch)
			if err == nil && successfulSends.Add(1) == 2 {
				cancel()
			}
			return retryAfter, err
		}, func(err error) {
			select {
			case deliveryErrors <- err:
			default:
			}
		}, func() {})
	}()
	<-delivered
	require.ErrorIs(t, ctx.Err(), context.Canceled, "the original batch must succeed before the deadline")
	require.EqualValues(t, 3, requests.Load())
	select {
	case err := <-deliveryErrors:
		require.ErrorIs(t, err, io.EOF, "the first upload was disconnected without a response")
	default:
		t.Fatal("the collector did not report the disconnect")
	}

	announcement, failedBusiness, retriedBusiness := <-attempts, <-attempts, <-attempts
	for _, attempt := range []requestAttempt{announcement, failedBusiness, retriedBusiness} {
		require.NoError(t, attempt.err)
		require.True(t, attempt.verifiedIdentity, "expected the dedicated telemetry client certificate")
		require.Equal(t, http.MethodPost, attempt.method)
		require.Equal(t, "/api/network-telemetry/v1alpha1/batches", attempt.path)
		require.Equal(t, "application/json", attempt.contentType)
	}
	require.Equal(t, failedBusiness.body, retriedBusiness.body, "retry must preserve every serialized byte")
	var announcementBatch, batch observability.Batch
	require.NoError(t, json.Unmarshal(announcement.body, &announcementBatch))
	require.NoError(t, announcementBatch.Validate(time.Now()))
	require.Equal(t, source, announcementBatch.Source)
	require.Len(t, announcementBatch.Windows, 2)
	for _, window := range announcementBatch.Windows {
		require.EqualValues(t, 1, window.Sequence)
		require.True(t, window.BusinessConfigured)
		require.Nil(t, window.Business, "the first batch declares configured paths without claiming traffic")
	}
	require.NoError(t, json.Unmarshal(failedBusiness.body, &batch))
	require.NoError(t, batch.Validate(time.Now()))
	require.Equal(t, source, batch.Source)
	require.Len(t, batch.Windows, 2)
	observed := make(map[observability.NodeRef]observability.BusinessWindow)
	for _, window := range batch.Windows {
		require.EqualValues(t, 2, window.Sequence)
		require.True(t, window.BusinessConfigured)
		require.NotNil(t, window.Business)
		observed[window.Destination] = *window.Business
	}
	require.Equal(t, map[observability.NodeRef]observability.BusinessWindow{
		directTarget: {UpBytes: 123, DownBytes: 21},
		relayTarget:  {DownBytes: 45},
	}, observed)
}
