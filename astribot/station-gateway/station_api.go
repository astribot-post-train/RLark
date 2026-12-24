package main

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
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// stationAPI is station-api.json beside the service's configuration: Station
// API's address and the file beside it that holds its CA. The installer lays
// both on a new machine, the keeper on every machine its pod runs on.
type stationAPI struct {
	URL string `json:"url"`
	CA  string `json:"ca"`
}

const stationAPIFile = "station-api.json"

// errNoStationAPI is a node that has no station-api.json: it asks nothing.
var errNoStationAPI = errors.New(stationAPIFile + " is not there")

// stationAPIOf reads station-api.json of the directory and the CA it names.
func stationAPIOf(directory string) (string, []byte, error) {
	data, err := os.ReadFile(filepath.Join(directory, stationAPIFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, errNoStationAPI
	}
	var api stationAPI
	if err == nil {
		err = json.Unmarshal(data, &api)
	}
	var ca []byte
	if err == nil {
		ca, err = os.ReadFile(filepath.Join(directory, api.CA))
	}
	if err != nil {
		return "", nil, fmt.Errorf("%s is not usable: %v", stationAPIFile, err)
	}
	return api.URL, ca, nil
}

// stationAPISource is what the keeper's pod was given of Station API, and the
// directory of the service's configuration to lay it in.
type stationAPISource struct{ directory, url, caFile string }

// lay keeps station-api.json and its CA (written first) beside the service's
// configuration, so a machine installed earlier or whose Station API moved
// gets them with the DaemonSet.
func (s stationAPISource) lay() error {
	ca, err := os.ReadFile(s.caFile)
	if err != nil {
		return err
	}
	if _, err := nodefile.Store(filepath.Join(s.directory, "ca.crt"), ca, 0644); err != nil {
		return err
	}
	pointer, _ := json.Marshal(stationAPI{URL: s.url, CA: "ca.crt"})
	_, err = nodefile.Store(filepath.Join(s.directory, stationAPIFile), append(pointer, '\n'), 0644)
	return err
}

// stationClient asks Station API under this node's own identity, its
// WireGuard key, and remembers for the healer how that last went.
type stationClient struct {
	directory string // holds station-api.json
	key       wgtypes.Key
	// hubURL and hubCAFile are for askAsHub where there is no station-api.json.
	hubURL, hubCAFile string

	mu      sync.Mutex
	url     string    // asked last, "" when nothing was asked yet
	reached time.Time // when it last answered, whatever it answered
}

// provable is a request that carries the proof of the node's key: one that embeds nodeapi.KeyProof.
type provable interface{ SetKeyProof(nodeapi.KeyProof) }

// ask posts the request to the address station-api.json names, which it
// returns too, for what the caller says.
func (c *stationClient) ask(path string, request provable) (string, int, []byte, error) {
	url, ca, err := stationAPIOf(c.directory)
	if err != nil {
		return url, 0, nil, err
	}
	status, data, err := c.post(url, ca, path, request)
	return url, status, data, err
}

// askAsHub is ask for what only a hub asks. A hub whose tunnel a pod runs has
// no station-api.json: its pod is given the address and mounts the CA.
func (c *stationClient) askAsHub(path string, request provable) (int, []byte, error) {
	url, ca, err := stationAPIOf(c.directory)
	if errors.Is(err, errNoStationAPI) && c.hubURL != "" {
		url = c.hubURL
		ca, err = os.ReadFile(c.hubCAFile)
	}
	if err != nil {
		return 0, nil, err
	}
	return c.post(url, ca, path, request)
}

// post sends the request: the first answer is a challenge, the second, to the
// same request with the proof of the key, the answer. It returns the status
// and the body of the answer.
func (c *stationClient) post(url string, ca []byte, path string, request provable) (int, []byte, error) {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 10 * time.Second, Transport: transport}
	request.SetKeyProof(nodeapi.KeyProof{PublicKey: c.key.PublicKey().String()})
	for range 2 {
		body, _ := json.Marshal(request)
		response, err := client.Post(strings.TrimRight(url, "/")+path, "application/json", bytes.NewReader(body))
		c.asked(url, err == nil)
		if err != nil {
			return 0, nil, fmt.Errorf("Station API is not reached: %v", err)
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		if err != nil {
			return response.StatusCode, nil, fmt.Errorf("Station API at %s answered %d and what cannot be read: %v",
				url, response.StatusCode, err)
		}
		if response.StatusCode != http.StatusUnauthorized {
			return response.StatusCode, data, nil
		}
		proof, err := proveKey(c.key, data)
		if err != nil {
			return response.StatusCode, nil, fmt.Errorf("Station API at %s gave no key to prove this node's to: %v", url, err)
		}
		request.SetKeyProof(proof)
	}
	return http.StatusUnauthorized, nil, fmt.Errorf("Station API at %s did not take the proof of this node's key", url)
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

func (c *stationClient) asked(url string, answered bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.url = url
	if answered {
		c.reached = time.Now()
	}
}

func (c *stationClient) lastAsked() (url string, reached time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.url, c.reached
}
