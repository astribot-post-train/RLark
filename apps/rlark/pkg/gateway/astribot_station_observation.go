package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

// stationObservation is how the routes that read a station's member cluster reach it: its running images and
// its body state.
func (g *Gateway) stationObservation() stations.ObservationRoutes {
	return stations.ObservationRoutes{
		StationClient:    g.stationClient,
		ClusterNamespace: g.clusterNamespace,
		ReadMember:       g.readStationMember,
		RespondKubeError: respondKubeError,
		RespondRefusal:   respondRefusal,
	}
}

func (g *Gateway) readStationMember(ctx context.Context, agentID, path string) (*http.Response, error) {
	answer, err := g.proxyKubeRequest(ctx, http.MethodGet, agentID, path, nil)
	// What failed, without the Gateway's internal URL: the message is shown to the viewer, in a close frame's 123 bytes.
	if failed, ok := errors.AsType[*url.Error](err); ok {
		err = failed.Err
	}
	return answer, err
}
