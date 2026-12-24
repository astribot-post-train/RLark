package stationapi

import (
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/propagation"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// networkPropagation answers a node that waits for its peers to take its key (station-gateway --await-peers), for its
// own identity: the verdict on the wait by its peers' reports of it, with the state it sends back next time.
func (a *API) networkPropagation(w http.ResponseWriter, r *http.Request) {
	var request nodeapi.PropagationRequest[propagation.State]
	if !decodeBody(w, r, &request) || !a.Keys.proven(w, r, request.KeyProof) {
		return
	}
	holder := a.Keys.requestHolder(w, r, request.PublicKey, "network propagation")
	if holder == nil {
		return
	}
	seen := propagation.Evidence{Handshakes: request.Handshakes}
	if err := seen.ReadPeers(r.Context(), a.Keys.Client, a.Keys.Enrolled, holder.Member(), holder.Config); err != nil {
		unavailable(w, r, "network propagation", err, "the peers' observations are unavailable")
		return
	}
	seen.At = a.Keys.Now()
	if request.State.Since.IsZero() || request.State.Since.After(seen.At) {
		request.State.Since = seen.At
	}
	verdict := request.State.Judge(seen, "")
	httpjson.Write(w, http.StatusOK, nodeapi.PropagationAnswer[propagation.State]{
		State: request.State, Message: verdict.Message, Failure: verdict.Failure,
	})
}
