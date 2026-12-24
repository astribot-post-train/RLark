// Package pinnedhttp makes the HTTP client of a program that trusts one CA, as every caller of Station API does.
package pinnedhttp

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"time"
)

// Client trusts only what the CA (PEM) signed; timeout bounds a request with its body.
func Client(ca []byte, timeout time.Duration) (*http.Client, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("the CA holds no certificate")
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}},
	}, nil
}
