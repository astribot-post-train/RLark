// Package stationapi asks Station API what a node may ask under its own
// identity, its WireGuard key, and keeps the file that says where it is.
package stationapi

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// Client asks Station API and remembers for the tunnel's repairs how that last went.
type Client struct {
	Directory string // holds station-api.json
	Key       wgtypes.Key
	// HubURL and HubCAFile are for AskAsHub where there is no station-api.json.
	HubURL, HubCAFile string

	mu      sync.Mutex
	url     string    // asked last, "" when nothing was asked yet
	reached time.Time // when it last answered, whatever it answered
}

// Request carries the proof of the node's key: it embeds nodeapi.KeyProof.
type Request interface{ SetKeyProof(nodeapi.KeyProof) }

// Answer is what Station API at URL answered.
type Answer struct {
	URL    string
	Status int
	Body   []byte
}

func (a Answer) String() string { return fmt.Sprintf("Station API at %s answered %d", a.URL, a.Status) }

// Ask posts the request to the address station-api.json names.
func (c *Client) Ask(path string, request Request) (Answer, error) {
	url, ca, err := read(c.Directory)
	if err != nil {
		return Answer{}, err
	}
	return c.post(url, ca, path, request)
}

// AskAsHub is Ask for what only a hub asks. A hub whose tunnel a pod runs has
// no station-api.json: its pod is given the address and mounts the CA.
func (c *Client) AskAsHub(path string, request Request) (Answer, error) {
	url, ca, err := read(c.Directory)
	if errors.Is(err, ErrNoFile) && c.HubURL != "" {
		url = c.HubURL
		ca, err = os.ReadFile(c.HubCAFile)
	}
	if err != nil {
		return Answer{}, err
	}
	return c.post(url, ca, path, request)
}

// post sends the request: the first answer is a challenge, the second, to the
// same request with the proof of the key, the answer.
func (c *Client) post(url string, ca []byte, path string, request Request) (Answer, error) {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 10 * time.Second, Transport: transport}
	request.SetKeyProof(nodeapi.KeyProof{PublicKey: c.Key.PublicKey().String()})
	for range 2 {
		body, _ := json.Marshal(request)
		response, err := client.Post(strings.TrimRight(url, "/")+path, "application/json", bytes.NewReader(body))
		c.noteAsked(url, err == nil)
		if err != nil {
			return Answer{}, fmt.Errorf("Station API is not reached: %v", err)
		}
		answer := Answer{URL: url, Status: response.StatusCode}
		answer.Body, err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		if err != nil {
			return Answer{}, fmt.Errorf("%s and what cannot be read: %v", answer, err)
		}
		if answer.Status != http.StatusUnauthorized {
			return answer, nil
		}
		proof, err := proveKey(c.Key, answer.Body)
		if err != nil {
			return Answer{}, fmt.Errorf("Station API at %s gave no key to prove this node's to: %v", url, err)
		}
		request.SetKeyProof(proof)
	}
	return Answer{}, fmt.Errorf("Station API at %s did not take the proof of this node's key", url)
}

// proveKey answers a challenge: an HMAC of it under the secret the node's key shares with the server's.
func proveKey(key wgtypes.Key, challenge []byte) (nodeapi.KeyProof, error) {
	var asked nodeapi.Challenge
	_ = json.Unmarshal(challenge, &asked)
	nonce, _ := base64.StdEncoding.DecodeString(asked.Challenge)
	serverKey, _ := base64.StdEncoding.DecodeString(asked.ServerKey)
	public, err := ecdh.X25519().NewPublicKey(serverKey)
	if err != nil {
		return nodeapi.KeyProof{}, err
	}
	private, _ := ecdh.X25519().NewPrivateKey(key[:])
	shared, err := private.ECDH(public)
	if err != nil {
		return nodeapi.KeyProof{}, err
	}
	mac := hmac.New(sha256.New, shared)
	mac.Write([]byte(nodeapi.ProofLabel))
	mac.Write(nonce)
	return nodeapi.KeyProof{PublicKey: key.PublicKey().String(), Challenge: asked.Challenge,
		Proof: base64.StdEncoding.EncodeToString(mac.Sum(nil))}, nil
}

func (c *Client) noteAsked(url string, answered bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.url = url
	if answered {
		c.reached = time.Now()
	}
}

// LastAsked is the address asked last, "" when nothing was asked yet, and when
// Station API last answered, whatever it answered.
func (c *Client) LastAsked() (url string, reached time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.url, c.reached
}
