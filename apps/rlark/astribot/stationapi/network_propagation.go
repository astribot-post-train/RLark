package stationapi

import (
	"net/http"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

type propagationRequest struct {
	documentRequest
	State stationidentity.PropagationState `json:"state"`
	// Handshakes are the node's own last handshakes, by the peer's key.
	Handshakes map[string]time.Time `json:"handshakes,omitempty"`
}

// ServePropagation answers a node that waits for its peers to take its key (station-gateway --await-peers), for its
// own identity: its peers' reports of it and the verdict on the wait, with the state it sends back next time.
func (d *NetworkDocuments) ServePropagation(w http.ResponseWriter, r *http.Request) {
	var request propagationRequest
	if !decodeBody(w, r, &request) || !d.proven(w, r, request.documentRequest) {
		return
	}
	holder, err := d.holder(r.Context(), request.PublicKey)
	if err != nil {
		unavailable(w, r, "network propagation", err, "network document storage unavailable")
		return
	}
	if holder == nil {
		writeError(w, r, http.StatusNotFound, "no document for this key")
		return
	}
	peers, keepalive, err := stationidentity.Propagation(r.Context(), d.Client, d.Enrolled, holder.Member(), holder.Config)
	if err != nil {
		unavailable(w, r, "network propagation", err, "the peers' observations are unavailable")
		return
	}
	now := d.Now()
	if request.State.Since.IsZero() || request.State.Since.After(now) {
		request.State.Since = now
	}
	message, verdict := stationidentity.JudgePropagation(&request.State, peers, request.Handshakes, keepalive, "", now)
	answer := map[string]any{"peers": peers, "state": request.State, "message": message}
	if verdict != nil {
		answer["failure"] = verdict.Error()
	}
	writeJSON(w, http.StatusOK, answer)
}
