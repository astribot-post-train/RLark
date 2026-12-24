package server

import (
	"context"
	"hash/fnv"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
)

// networkAdmission bounds the telemetry intake: requests at once, their rate, and the rate of one source.
type networkAdmission struct {
	global  *rate.Limiter
	sources [256]*rate.Limiter
	active  chan struct{}
}

func newNetworkAdmission() *networkAdmission {
	a := &networkAdmission{global: rate.NewLimiter(24, 8), active: make(chan struct{}, 4)}
	for i := range a.sources {
		a.sources[i] = rate.NewLimiter(2, 4)
	}
	return a
}

func (a *networkAdmission) acquire(uid string) bool {
	select {
	case a.active <- struct{}{}:
	default:
		return false
	}
	key := fnv.New32a()
	_, _ = key.Write([]byte(uid))
	if a.sources[key.Sum32()%uint32(len(a.sources))].Allow() && a.global.Allow() {
		return true
	}
	<-a.active
	return false
}

// admitNetworkTelemetry holds a telemetry certificate to its one route and takes a slot and a deadline for its request;
// every other certificate passes. It runs before the revocation check, so it also limits the database reads of that
// check. A request that is not admitted has been answered.
func (s *Server) admitNetworkTelemetry(ctx *gin.Context, meta map[string]string) (release func(), admitted bool) {
	if meta[apis.MetaCertRole] != observability.CertificateRole {
		return func() {}, true
	}
	if ctx.FullPath() != "/api/"+observability.BatchPath || ctx.Request.Method != http.MethodPost {
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "node telemetry certificate is scoped to telemetry intake"})
		return nil, false
	}
	if !s.networkAdmission.acquire(meta[observability.CertMetaNodeUID]) {
		ctx.Header("Retry-After", "1")
		ctx.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "network telemetry intake is busy"})
		return nil, false
	}
	deadline := time.Now().Add(10 * time.Second)
	requestCtx, cancel := context.WithDeadline(ctx.Request.Context(), deadline)
	ctx.Request = ctx.Request.WithContext(requestCtx)
	// The context does not end a read of the body: the connection takes the deadline too, for this request only.
	connection := http.NewResponseController(ctx.Writer)
	_ = connection.SetReadDeadline(deadline)
	return func() {
		_ = connection.SetReadDeadline(time.Time{})
		cancel()
		<-s.networkAdmission.active
	}, true
}
