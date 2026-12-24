package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// startHeartbeatWhenReady keeps the heartbeat for a tunnel whose agent says it is ready. An agent that is connected
// and not ready (its first watches have not synced) can be reached through its tunnel, and its cluster or node reads
// Offline until it connects anew as ready.
func (s *Server) startHeartbeatWhenReady(request *http.Request, agentID, role string) error {
	if request.Header.Get(apis.RemoteDialerReadyHeader) != "true" {
		return nil
	}
	return s.startAgentHeartbeat(request.Context(), agentID, role, uuid.NewString())
}

// serveTunnel serves an agent's tunnel for its whole session: the two log lines bracket it.
func (s *Server) serveTunnel(ctx *gin.Context, clientID string) {
	header := ctx.Request.Header
	logger := log.FromContext(ctx).WithValues("clientID", clientID, "role", header.Get(apis.RemoteDialerRoleHeader))
	logger.Info("Agent tunnel session started", "ready", header.Get(apis.RemoteDialerReadyHeader))
	s.dialerFactory.ServeHTTP(ctx.Writer, ctx.Request)
	logger.Info("Agent tunnel session ended")
}

// refuseWithoutClusterAgent answers 503 to a Kubernetes request while the cluster agent has no tunnel, and reports
// whether it did. Cluster-wide reads need that agent: a node agent's narrower RBAC would answer 403 (Pods, logs) in
// the seconds the cluster agent's tunnel is down after a restart.
func (s *Server) refuseWithoutClusterAgent(ctx *gin.Context, target, path string) bool {
	if !strings.HasPrefix(path, "/api/kubernetes/") {
		return false
	}
	if _, err := s.dialerFactory.GetDialer(ctx.Request.Context(), target); err == nil {
		return false
	}
	log.FromContext(ctx).Info("Cluster agent tunnel is not connected", "agentID", target, "path", path)
	ctx.Header("Retry-After", "5")
	ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": fmt.Sprintf("cluster agent %s has no active tunnel session", target)})
	return true
}

// logNodeAgentStandIn says that a dial meant for the cluster agent goes to a node agent.
func logNodeAgentStandIn(ctx context.Context, agentID, nodeName, clientKey string) {
	if clientKey != agentID && nodeName == "" {
		log.FromContext(ctx).Info("Cluster agent has no session; dialing a node agent", "agentID", agentID, "clientKey", clientKey)
	}
}
