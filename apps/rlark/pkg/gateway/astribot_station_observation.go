package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

func (g *Gateway) registerStationObservation(admin *gin.RouterGroup) {
	g.stationObservation().Register(admin)
}

// stationObservation is how the routes that read a station's member cluster reach it: its running images and
// its body state.
func (g *Gateway) stationObservation() stations.ObservationRoutes {
	return stations.ObservationRoutes{
		StationClient:    g.stationClient,
		Clusters:         stationClusterGVR,
		Enrollments:      networkEnrollmentGVR,
		ClusterNamespace: g.clusterNamespace,
		ReadMember:       g.readStationMember,
		RespondKubeError: respondKubeError,
		RespondError:     respondStationError,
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

func respondStationError(c *gin.Context, status int, kind stations.ErrorKind, message string) {
	respondError(c, status, stationErrorCode(kind), message)
}

func respondStationErrorWithDetails(c *gin.Context, status int, kind stations.ErrorKind, message string, details map[string]any) {
	respondErrorWithDetails(c, status, stationErrorCode(kind), message, details)
}

func stationErrorCode(kind stations.ErrorKind) string {
	codes := [...]string{
		stations.InvalidQuery:        CodeInvalidQueryParameter,
		stations.Conflict:            CodeResourceConflict,
		stations.NotFound:            CodeResourceNotFound,
		stations.UpstreamUnavailable: CodeUpstreamUnavailable,
		stations.InvalidRequest:      CodeInvalidRequest,
		stations.InvalidBody:         CodeInvalidRequestBody,
		stations.Forbidden:           CodeForbidden,
		stations.RobotBusy:           CodeRobotClaimBusy,
	}
	return codes[kind]
}
