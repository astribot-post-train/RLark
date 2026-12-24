package stationapi

import (
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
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
	holder := d.requestHolder(w, r, request.PublicKey, "network propagation")
	if holder == nil {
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
	httpjson.Write(w, http.StatusOK, answer)
}
