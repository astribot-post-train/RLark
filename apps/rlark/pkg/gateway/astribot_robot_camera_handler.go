package gateway

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/hardware"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

// cameraStreamOwner is whom a stream counts against: the IAM portal's user when the portal relays, else the caller.
func cameraStreamOwner(c *gin.Context) string {
	subject := actorOf(c)
	if strings.HasPrefix(subject, serviceAccountSubject+"astribot-iam-") {
		if user := strings.TrimSpace(c.GetHeader("X-IAM-User")); user != "" {
			return user
		}
	}
	return subject
}

// memberNodes lets the tenant's callers ask of the Nodes that exist.
func (g *Gateway) memberNodes() stations.MemberNodes {
	return stations.MemberNodes{
		ReadMember:   g.readStationMember,
		RespondError: respondErr,
		AuthorizeNode: func(c *gin.Context, namespace, name string) bool {
			if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
				return false
			}
			_, err := g.accessors["nodes"].get(c.Request.Context(), namespace, name, metav1.GetOptions{})
			if err != nil {
				respondKubeError(c, err.Error(), err)
			}
			return err == nil
		},
	}
}

func (g *Gateway) stationCameraRoutes() stations.CameraRoutes {
	return stations.CameraRoutes{
		MemberNodes: g.memberNodes(),
		AdmitStream: func(c *gin.Context) (func(), bool) {
			owner := cameraStreamOwner(c)
			if !g.cameraStreams.Acquire(owner, g.config.CameraMaxLiveStreams, g.config.CameraMaxLiveStreamsPerUser) {
				c.Header("Retry-After", "2")
				respondError(c, http.StatusTooManyRequests, "camera_stream_limit_exceeded", "camera live stream limit exceeded")
				return nil, false
			}
			return func() { g.cameraStreams.Release(owner) }, true
		},
	}
}

func (g *Gateway) registerStationCameraRoutes(nodes gin.IRouter) {
	g.stationCameraRoutes().Register(nodes)
	stations.StationLogRoutes{MemberNodes: g.memberNodes()}.Register(nodes, requireOperator())
	hardware.Routes{
		MemberNodes: g.memberNodes(), IsAdmin: isAdmin, MayReadSummary: mayReadHardwareSummary,
	}.Register(nodes, requireOperator())
	nodes.POST("/:name/cameras/:camera/whep", requireAdmin(), g.openCameraWHEP)
	nodes.PUT("/:name/cameras/:camera/whep/:session", requireAdmin(), g.updateCameraWHEP)
	nodes.DELETE("/:name/cameras/:camera/whep/:session", requireAdmin(), g.updateCameraWHEP)
}
