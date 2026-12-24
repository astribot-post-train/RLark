package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

const roleOperator = "operator"

func isOperator(c *gin.Context) bool {
	role := c.GetString(authRoleKey)
	return role == roleAdmin || role == roleOperator
}

func isAdmin(c *gin.Context) bool { return c.GetString(authRoleKey) == roleAdmin }

// mayReadHardwareSummary lets the Fleet Dashboard's own account read what is otherwise an administrator's.
func mayReadHardwareSummary(c *gin.Context) bool {
	return isAdmin(c) || isOperator(c) && actorOf(c) == serviceAccountSubject+"fleet-dashboard"
}

func requireOperator() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !isOperator(c) {
			respondError(c, http.StatusForbidden, CodeForbidden, "administrator or operator access required")
			return
		}
		c.Next()
	}
}
