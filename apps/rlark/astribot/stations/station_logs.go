package stations

import (
	"context"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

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
	answer, err := r.ReadMember(ctx, agent, robotAddonPods+"/"+pod+"/log?container=station&tailLines=200&limitBytes=131072")
	if err != nil {
		return "", badGateway("Station logs: %v", err)
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusOK {
		return "", badGateway("Station logs: HTTP %d", answer.StatusCode)
	}
	logs, err := io.ReadAll(io.LimitReader(answer.Body, 131072))
	if err != nil {
		return "", badGateway("Station logs: %v", err)
	}
	return string(logs), nil
}
