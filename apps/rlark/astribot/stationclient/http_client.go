// Package stationclient reaches Station API: the verified connection of a node's agent, and what the Gateway reads
// through its own.
package stationclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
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

// PostJSON posts body with the bearer token, and answers the status and the first MB of what came back.
func PostJSON(ctx context.Context, client *http.Client, url, token string, body []byte) (int, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, answer, err
}
