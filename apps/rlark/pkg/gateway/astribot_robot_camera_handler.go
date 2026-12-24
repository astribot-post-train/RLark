package gateway

import (
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/hardware"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

// cameraStreamLimiter bounds the live camera streams the Gateway relays at once, in all and per user: each stream
// holds a member API server proxy connection for as long as someone watches.
type cameraStreamLimiter struct {
	mu      sync.Mutex
	total   int
	perUser map[string]int
}

func (l *cameraStreamLimiter) acquire(user string, globalLimit, userLimit int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.perUser == nil {
		l.perUser = make(map[string]int)
	}
	if globalLimit > 0 && l.total >= globalLimit || userLimit > 0 && l.perUser[user] >= userLimit {
		return false
	}
	l.total++
	l.perUser[user]++
	return true
}

func (l *cameraStreamLimiter) release(user string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	l.perUser[user]--
	if l.perUser[user] == 0 {
		delete(l.perUser, user)
	}
}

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
			if !g.cameraStreams.acquire(owner, g.config.CameraMaxLiveStreams, g.config.CameraMaxLiveStreamsPerUser) {
				c.Header("Retry-After", "2")
				respondError(c, http.StatusTooManyRequests, "camera_stream_limit_exceeded", "camera live stream limit exceeded")
				return nil, false
			}
			return func() { g.cameraStreams.release(owner) }, true
		},
	}
}

func (g *Gateway) registerStationCameraRoutes(nodes gin.IRouter) {
	g.stationCameraRoutes().Register(nodes)
	stations.StationLogRoutes{MemberNodes: g.memberNodes()}.Register(nodes, requireOperator())
	hardware.Routes{
		MemberNodes: g.memberNodes(), IsAdmin: isAdmin, MayReadSummary: mayReadHardwareSummary,
	}.Register(nodes, requireOperator())
	nodes.GET("/:name/cameras/:camera/video", g.cameraVideoSource)
}

// cameraVideoSource answers the video relay (the Addon video-relay), which asks with a viewer's own cookie before and
// while it sends that viewer a camera's H.264: this person may watch, and the robot is at this address. The relay ends
// the video at once on 401, 403 and 404, so a Node that cannot be read is 503.
func (g *Gateway) cameraVideoSource(c *gin.Context) {
	namespace, name := c.Query("namespace"), c.Param("name")
	if view := c.Param("camera"); view != "wall" && !stations.IsRobotCameraView(view) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "no such camera: "+view)
		return
	}
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return
	}
	found, err := g.accessors["nodes"].get(c.Request.Context(), namespace, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		respondKubeError(c, err.Error(), err)
		return
	}
	if err != nil {
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "the Node cannot be read: "+err.Error())
		return
	}
	for _, address := range found.(*rlarkv1alpha1.Node).Status.Addresses {
		if address.Type == corev1.NodeInternalIP {
			c.JSON(http.StatusOK, gin.H{"source": address.Address})
			return
		}
	}
	respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, name+" has no address")
}
