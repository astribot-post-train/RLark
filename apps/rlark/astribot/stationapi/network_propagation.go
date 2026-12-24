package stationapi

import (
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// ServePropagation answers a node that waits for its peers to take its key (station-gateway --await-peers), for its
// own identity: its peers' reports of it and the verdict on the wait, with the state it sends back next time.
func (d *NetworkDocuments) ServePropagation(w http.ResponseWriter, r *http.Request) {
	var request nodeapi.PropagationRequest[stationidentity.PropagationState]
	if !decodeBody(w, r, &request) || !d.proven(w, r, request.KeyProof) {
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
	answer := struct {
		nodeapi.PropagationAnswer[stationidentity.PropagationState]
		Peers []stationidentity.PeerPropagation `json:"peers"`
	}{Peers: peers}
	answer.State, answer.Message = request.State, message
	if verdict != nil {
		answer.Failure = verdict.Error()
	}
	writeJSON(w, http.StatusOK, answer)
}
