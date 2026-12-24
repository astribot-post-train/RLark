package stations

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

// stationLogLimit bounds a log in bytes: a kubelet asked for so many may answer with slightly more.
const stationLogLimit = 128 << 10

// stationLogs reads the bounded tail of the standing Station container.
func (r CameraRoutes) stationLogs(c *gin.Context) {
	agent, pod, ok := r.RunningRobotAddon(c)
	if !ok {
		return
	}
	logs, refused := r.readStationLogs(c.Request.Context(), agent, pod)
	if refused != nil {
		r.RespondError.refusal(c, refused)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"logs": logs})
}

func (r CameraRoutes) readStationLogs(ctx context.Context, agent, pod string) (string, *refusal) {
	path := fmt.Sprintf("%s/%s/log?container=station&tailLines=200&limitBytes=%d", robotAddonPods, pod, stationLogLimit)
	answer, err := r.ReadMember(ctx, agent, path)
	if err != nil {
		return "", badGateway("Station logs: %v", err)
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusOK {
		return "", badGateway("Station logs: HTTP %d", answer.StatusCode)
	}
	logs, err := io.ReadAll(io.LimitReader(answer.Body, stationLogLimit))
	if err != nil {
		return "", badGateway("Station logs: %v", err)
	}
	return string(logs), nil
}
