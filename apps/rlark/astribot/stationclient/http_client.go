// Package stationclient reaches Station API: the verified connection of a node's agent, and what the Gateway reads
// through its own.
package stationclient

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTPSOrigin parses address and says whether it is https://host[:port] and nothing more.
func HTTPSOrigin(address string) (origin *url.URL, valid bool) {
	origin, err := url.Parse(address)
	return origin, err == nil && origin.Host != "" && strings.TrimSuffix(address, "/") == "https://"+origin.Host
}

// NewHTTPClient reaches Station API verified by the CA of caFile (read with read), and follows no redirect:
// a redirect would carry the caller's credential elsewhere.
func NewHTTPClient(read func(string) ([]byte, error), caFile string, timeout time.Duration) (*http.Client, error) {
	pem, err := read(caFile)
	if err != nil {
		return nil, errors.New("read Station API CA")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("invalid Station API CA")
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("Station API redirects are not allowed")
		},
	}, nil
}
