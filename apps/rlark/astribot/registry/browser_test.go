package registry

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRegistryBrowserRejectsUntrustedTLSAndCancellation(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) { writer.WriteHeader(http.StatusOK) }))
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "https://")
	account := Account{Registry: address, Username: "robot", Password: "secret"}
	browser := NewBrowser([]string{address})
	_, err := browser.request(context.Background(), account, http.MethodGet, "/v2/_catalog", nil)
	require.Error(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = browser.request(ctx, account, http.MethodGet, "/v2/_catalog", nil)
	require.ErrorIs(t, err, context.Canceled)
}

func TestRegistryBrowserDoesNotFollowRedirect(t *testing.T) {
	var targetRequests atomic.Int32
	target := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		targetRequests.Add(1)
		writer.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, target.URL, http.StatusFound)
	}))
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "https://")
	browser := NewBrowser([]string{address})
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	browser.HTTP.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	response, err := browser.request(context.Background(), Account{Registry: address, Username: "robot", Password: "secret"}, http.MethodGet, "/v2/_catalog", nil)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusFound, response.StatusCode)
	require.Zero(t, targetRequests.Load())
}

func TestRegistryHostAllowedCIDR(t *testing.T) {
	allowed := []string{"10.0.0.0/8", "192.168.0.0/16", "registry.example:5443"}
	for _, tc := range []struct {
		authority, host string
		want            bool
	}{
		{"10.11.14.128:5443", "10.11.14.128", true},
		{"192.168.31.2:5443", "192.168.31.2", true},
		{"192.0.2.1:5443", "192.0.2.1", false},
		{"registry.example:5443", "registry.example", true},
		{"registry.example:443", "registry.example", false},
		{"127.0.0.1:5443", "127.0.0.1", false},
		{"example.test:5443", "example.test", false},
	} {
		t.Run(tc.authority, func(t *testing.T) { require.Equal(t, tc.want, hostAllowed(allowed, tc.authority, tc.host)) })
	}
}
