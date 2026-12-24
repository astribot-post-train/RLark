package stationapi

import (
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/propagation"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// networkPropagation answers a node that waits for its peers to take its key (station-gateway --await-peers), for its
// own identity: its peers' reports of it and the verdict on the wait, with the state it sends back next time.
func (a *API) networkPropagation(w http.ResponseWriter, r *http.Request) {
	var request nodeapi.PropagationRequest[propagation.State]
	if !decodeBody(w, r, &request) || !a.Keys.proven(w, r, request.KeyProof) {
		return
	}
	holder := a.Keys.requestHolder(w, r, request.PublicKey, "network propagation")
	if holder == nil {
		return
	}
	peers, keepalive, err := propagation.Read(r.Context(), a.Keys.Client, a.Keys.Enrolled, holder.Member(), holder.Config)
	if err != nil {
		unavailable(w, r, "network propagation", err, "the peers' observations are unavailable")
		return
	}
	now := a.Keys.Now()
	if request.State.Since.IsZero() || request.State.Since.After(now) {
		request.State.Since = now
	}
	message, verdict := propagation.Judge(&request.State, peers, request.Handshakes, keepalive, "", now)
	answer := struct {
		nodeapi.PropagationAnswer[propagation.State]
		Peers []propagation.Peer `json:"peers"`
	}{Peers: peers}
	answer.State, answer.Message = request.State, message
	if verdict != nil {
		answer.Failure = verdict.Error()
	}
	httpjson.Write(w, http.StatusOK, answer)
}
