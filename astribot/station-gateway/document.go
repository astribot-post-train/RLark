package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sha256hex"
)

// ownDocument asks Station API for this node's document under its WireGuard
// key and stores it where the agent container does: the agent's pod needs the
// kubelet, which needs the control plane's name from the document. It returns
// what there is to say of the round; nothing without station-api.json.
func ownDocument(api *stationapi.Client, computed string) string {
	answer, err := api.Ask("/v1/network/document", &nodeapi.KeyProof{})
	switch {
	case errors.Is(err, stationapi.ErrNoFile):
		return ""
	case err != nil:
		return err.Error()
	case answer.Status == http.StatusNotFound:
		return "Station API at " + answer.URL + " has no document for this node's key; the node goes on with the one it has"
	case answer.Status != http.StatusOK:
		return answer.String()
	}
	var document nodeapi.Document
	if err := json.Unmarshal(answer.Body, &document); err != nil {
		return fmt.Sprintf("%s and what cannot be read: %v", answer, err)
	}
	if sha256hex.Of(document.Config) != document.ConfigHash {
		return "the document Station API at " + answer.URL + " gave does not match its hash"
	}
	// A hub's document holds its relay token: only root and the agent, whose directory it is, may read it.
	if err := os.Chmod(filepath.Dir(computed), 0700); err != nil {
		return fmt.Sprintf("protect the document: %v", err)
	}
	stored, err := nodefile.Store(computed, document.Config, 0644)
	if err != nil {
		return fmt.Sprintf("store the document: %v", err)
	}
	if stored {
		return "took another document from Station API at " + answer.URL + ": " + document.ConfigHash
	}
	return "has the document of Station API at " + answer.URL + ": " + document.ConfigHash
}

// reportLink posts link.json to Station API when it differs from sent, returning the latest sent
// bytes and a status message ("" if unchanged). It goes without the rlark timestamp, which changes
// on every response, whereas the rest only changes with the tunnel.
func reportLink(api *stationapi.Client, path string, sent []byte) ([]byte, string) {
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
	data, _ = json.Marshal(record.Link)
	if bytes.Equal(data, sent) {
		return sent, ""
	}
	answer, err := api.Ask("/v1/network/link", &nodeapi.LinkReport{Link: record.Link})
	switch {
	case errors.Is(err, stationapi.ErrNoFile):
		return sent, ""
	case err != nil:
		return sent, err.Error()
	case answer.Status != http.StatusNoContent:
		return sent, answer.String() + " to the link record"
	}
	return data, fmt.Sprintf("Station API at %s has the link record (%s since %d)", answer.URL, record.State, record.Since)
}

// askOwn asks Station API for the node's own document and gives it the link
// record, apart from the passes: asking must not wait for a pass, nor a pass
// for an answer.
func askOwn(api *stationapi.Client, computed, linkPath string) {
	var reported []byte
	forgotten := time.Now()
	const notAsking = stationapi.FileName + " is gone: not asking"
	document, record := statelog.Last(notAsking), statelog.Last("")
	for ; ; time.Sleep(30 * time.Second) {
		document.Say("own document: ", cmp.Or(ownDocument(api, computed), notAsking))
		// RLark keeps the record's only copy on the node's RLark Node (rlark.io/link), which a Node
		// made anew lacks: sent when it changed, and again every 10 minutes.
		if time.Since(forgotten) >= 10*time.Minute {
			reported, forgotten = nil, time.Now()
		}
		var state string
		if reported, state = reportLink(api, linkPath, reported); state != "" {
			record.Say("link record: ", state)
		}
	}
}
