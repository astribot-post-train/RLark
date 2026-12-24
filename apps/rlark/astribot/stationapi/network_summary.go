package stationapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationclient"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"k8s.io/client-go/dynamic"
)

// nodeNetwork answers the Gateway, which shows the credential both sides read from their file.
func (a *API) nodeNetwork(w http.ResponseWriter, r *http.Request, token string) {
	credential, err := stationclient.ReadGatewayCredential(a.GatewayCredentialFile)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "network summary credential is unavailable")
		return
	}
	expected := sha256.Sum256([]byte(credential))
	provided := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(expected[:], provided[:]) != 1 {
		writeError(w, r, http.StatusUnauthorized, "invalid service credential")
		return
	}
	var request stationresource.NodeNetworkRequest
	if !decodeBody(w, r, &request) {
		return
	}
	if err := request.Validate(); err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	summary, err := a.NetworkSummary.Read(r.Context(), request.ClusterID, request.NodeName)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "network summary is unavailable")
		return
	}
	httpjson.Write(w, http.StatusOK, summary)
}

// NodeNetworkSummaryReader answers what the Gateway shows of a node's network.
type NodeNetworkSummaryReader struct {
	Registry ClusterRegistry
	Client   dynamic.Interface
	Now      func() time.Time
}

// Read answers from the report of the Node that is in the cluster now.
func (s *NodeNetworkSummaryReader) Read(
	ctx context.Context, clusterID, nodeName string,
) (none stationresource.NodeNetworkSummary, err error) {
	reader, err := s.Registry.Reader(ctx, clusterID)
	if err != nil {
		return none, err
	}
	nodeUID, err := reader.CurrentNodeUID(ctx, nodeName)
	if err != nil {
		return none, err
	}
	namespace, err := agentNamespace(ctx, s.Client, clusterID)
	if err != nil {
		return none, err
	}
	enrollments := s.Client.Resource(stationresource.NetworkEnrollmentGVR).Namespace(namespace)
	return stationresource.ReadNodeNetwork(ctx, enrollments, nodeName, nodeUID, s.Now())
}
