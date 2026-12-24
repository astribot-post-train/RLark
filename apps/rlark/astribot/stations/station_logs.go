package stations

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

// stationLogLimit bounds a log in bytes: a kubelet asked for so many may answer with slightly more.
const stationLogLimit = 128 << 10

// StationLogRoutes reads the log of the Station container in a robot's model Addon.
type StationLogRoutes struct{ MemberNodes }

func (r StationLogRoutes) Register(nodes gin.IRouter, requireOperator gin.HandlerFunc) {
	nodes.GET("/:name/station-logs", requireOperator, r.stationLogs)
}

// stationLogs reads the bounded tail of the standing Station container.
func (r StationLogRoutes) stationLogs(c *gin.Context) {
	agent, pod, ok := r.RunningRobotAddon(c)
	if !ok {
		return
	}
	logs, refused := r.readStationLogs(c.Request.Context(), agent, pod)
	if refused != nil {
		r.RespondRefusal(c, refused)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"logs": logs})
}

func (r StationLogRoutes) readStationLogs(ctx context.Context, agent, pod string) (string, *refuse.Refusal) {
	path := fmt.Sprintf("%s/%s/log?container=station&tailLines=200&limitBytes=%d", robotAddonPods, pod, stationLogLimit)
	answer, err := r.ReadMember(ctx, agent, path)
	if err != nil {
		return "", refuse.Unavailable(fmt.Sprintf("Station logs: %v", err))
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusOK {
		return "", refuse.Unavailable(fmt.Sprintf("Station logs: HTTP %d", answer.StatusCode))
	}
	logs, err := io.ReadAll(io.LimitReader(answer.Body, stationLogLimit))
	if err != nil {
		return "", refuse.Unavailable(fmt.Sprintf("Station logs: %v", err))
	}
	return string(logs), nil
}
