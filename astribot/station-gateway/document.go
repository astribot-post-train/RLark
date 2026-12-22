package main

import (
	"bytes"
	"cmp"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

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

// documentProofLabel begins what the node's proof is an HMAC of
// (apps/rlark/astribot/stationidentity, NetworkDocuments).
const documentProofLabel = "rlark station network document v1"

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

// askStationAPI posts a request to Station API under this node's own
// identity, its WireGuard key: the first answer is a challenge, the second,
// to the same request with the proof of the key, the answer. It returns the
// status and the body of the answer.
func askStationAPI(url string, ca []byte, key wgtypes.Key, path string, request map[string]any) (int, []byte, error) {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 10 * time.Second, Transport: transport}
	private, _ := ecdh.X25519().NewPrivateKey(key[:])
	request["public_key"] = key.PublicKey().String()
	for range 2 {
		body, _ := json.Marshal(request)
		response, err := client.Post(strings.TrimRight(url, "/")+path, "application/json", bytes.NewReader(body))
		askedAPI.Lock()
		askedAPI.url = url
		if err == nil {
			askedAPI.reached = time.Now()
		}
		askedAPI.Unlock()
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
		var answer struct {
			Challenge string `json:"challenge"`
			ServerKey string `json:"server_key"`
		}
		_ = json.Unmarshal(data, &answer)
		challenge, _ := base64.StdEncoding.DecodeString(answer.Challenge)
		serverKey, _ := base64.StdEncoding.DecodeString(answer.ServerKey)
		public, err := ecdh.X25519().NewPublicKey(serverKey)
		var shared []byte
		if err == nil {
			shared, err = private.ECDH(public)
		}
		if err != nil {
			return response.StatusCode, nil, fmt.Errorf("Station API at %s gave no key to prove this node's to: %v", url, err)
		}
		mac := hmac.New(sha256.New, shared)
		mac.Write([]byte(documentProofLabel))
		mac.Write(challenge)
		request["challenge"], request["proof"] = answer.Challenge, base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	return http.StatusUnauthorized, nil, fmt.Errorf("Station API at %s did not take the proof of this node's key", url)
}

// ask is askStationAPI at the address station-api.json of the directory
// names; it returns that address too, for what the caller says.
func ask(directory string, key wgtypes.Key, path string, request map[string]any) (string, int, []byte, error) {
	url, ca, err := stationAPIOf(directory)
	if err != nil {
		return url, 0, nil, err
	}
	status, data, err := askStationAPI(url, ca, key, path, request)
	return url, status, data, err
}

// ownDocument asks Station API for this node's document under its WireGuard
// key and stores it where the agent container does: the agent's pod needs the
// kubelet, which needs the control plane's name from the document. It returns
// what there is to say of the round; nothing without station-api.json.
func ownDocument(directory string, key wgtypes.Key, computed string) string {
	url, status, data, err := ask(directory, key, "/v1/network/document", map[string]any{})
	switch {
	case errors.Is(err, errNoStationAPI):
		return ""
	case err != nil:
		return err.Error()
	case status == http.StatusNotFound:
		return "Station API at " + url + " has no document for this node's key; the node goes on with the one it has"
	case status != http.StatusOK:
		return fmt.Sprintf("Station API at %s answered %d", url, status)
	}
	var answer struct {
		Config     json.RawMessage `json:"config"`
		ConfigHash string          `json:"config_hash"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return fmt.Sprintf("Station API at %s answered %d and what cannot be read: %v", url, status, err)
	}
	if sum := sha256.Sum256(answer.Config); hex.EncodeToString(sum[:]) != answer.ConfigHash {
		return "the document Station API at " + url + " gave does not match its hash"
	}
	// A hub's document holds its relay token: only root and the agent, whose directory it is, may read it.
	if err := os.Chmod(filepath.Dir(computed), 0700); err != nil {
		return fmt.Sprintf("protect the document: %v", err)
	}
	if had, _ := os.ReadFile(computed); !bytes.Equal(had, answer.Config) {
		if err := replaceFile(computed, bytes.NewReader(answer.Config), 0644); err != nil {
			return fmt.Sprintf("store the document: %v", err)
		}
		return "took another document from Station API at " + url + ": " + answer.ConfigHash
	}
	return "has the document of Station API at " + url + ": " + answer.ConfigHash
}

// reportLink posts link.json to Station API when it differs from sent, returning the latest sent
// bytes and a status message ("" if unchanged). The rlark timestamp is stripped since it changes
// on every response, whereas the rest only changes with the tunnel.
func reportLink(directory string, key wgtypes.Key, path string, sent []byte) ([]byte, string) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return sent, "" // a hub, or no pass has written it yet
	}
	var record link
	if err == nil {
		err = json.Unmarshal(data, &record)
	}
	if err != nil {
		return sent, fmt.Sprintf("read %s: %v", path, err)
	}
	record.RLark = 0
	data, _ = json.Marshal(record)
	if bytes.Equal(data, sent) {
		return sent, ""
	}
	url, status, _, err := ask(directory, key, "/v1/network/link", map[string]any{"link": json.RawMessage(data)})
	switch {
	case errors.Is(err, errNoStationAPI):
		return sent, ""
	case err != nil:
		return sent, err.Error()
	case status != http.StatusNoContent:
		return sent, fmt.Sprintf("Station API at %s answered %d to the link record", url, status)
	}
	return data, fmt.Sprintf("Station API at %s has the link record (%s since %d)", url, record.State, record.Since)
}

// askOwn asks Station API for the node's own document and gives it the link
// record, apart from the passes: asking must not wait for a pass, nor a pass
// for an answer.
func askOwn(key wgtypes.Key, linkPath string) {
	directory := filepath.Dir(*configPath)
	var reported []byte
	forgotten := time.Now()
	const notAsking = stationAPIFile + " is gone: not asking"
	document, record := lastSaid(notAsking), lastSaid("")
	for ; ; time.Sleep(30 * time.Second) {
		document.say("own document: ", cmp.Or(ownDocument(directory, key, *computedPath), notAsking))
		// RLark keeps the record's only copy on the node's RLark Node (rlark.io/link), which a Node
		// made anew lacks: sent when it changed, and again every 10 minutes.
		if time.Since(forgotten) >= 10*time.Minute {
			reported, forgotten = nil, time.Now()
		}
		var state string
		if reported, state = reportLink(directory, key, linkPath, reported); state != "" {
			record.say("link record: ", state)
		}
	}
}
