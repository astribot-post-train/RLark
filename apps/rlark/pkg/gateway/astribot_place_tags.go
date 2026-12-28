package gateway

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/placetags"
)

// handlePlaceTags answers GET /place-tags: the gripper tags of every place of the first ?rows= rows, as JSON (the default)
// or as the sheets to print (format=pdf); format=desk is the desk sheet, the same everywhere.
func (g *Gateway) handlePlaceTags(c *gin.Context) {
	rows, err := strconv.Atoi(c.DefaultQuery("rows", "13"))
	if err != nil || rows < 1 || rows > placetags.MaxRows {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, fmt.Sprintf("rows is 1 to %d", placetags.MaxRows))
		return
	}
	switch c.DefaultQuery("format", "json") {
	case "json":
		c.JSON(http.StatusOK, gin.H{"items": placetags.Places(rows)})
	case "pdf":
		c.Data(http.StatusOK, "application/pdf", placetags.GripperSheets(placetags.Places(rows)))
	case "desk":
		c.Data(http.StatusOK, "application/pdf", placetags.DeskSheet())
	default:
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "format is json, pdf or desk")
	}
}
