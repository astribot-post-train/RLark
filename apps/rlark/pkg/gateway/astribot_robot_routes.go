package gateway

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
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

func (g *Gateway) registerRobotRoutes(nodes gin.IRouter) {
	g.robotControlRoutes().Register(nodes, requireOperator())
	nodes.POST("/:name/machine-restart", requireAdmin(), g.handleMachineRestart)
	nodes.PUT("/:name/robot-holder", requireOperator(), g.handleSetRobotHolder)
	g.registerStationCameraRoutes(nodes)
}

func (g *Gateway) nodeStore() stations.NodeStore {
	nodes := g.accessors["nodes"]
	return stations.NodeStore{
		GetNode: func(ctx context.Context, ns, name string) (*rlarkv1alpha1.Node, error) {
			return resultAs[*rlarkv1alpha1.Node](nodes.get(ctx, ns, name, metav1.GetOptions{}))
		},
		ListNodes: func(ctx context.Context, ns string, opts metav1.ListOptions) (*rlarkv1alpha1.NodeList, error) {
			return resultAs[*rlarkv1alpha1.NodeList](nodes.list(ctx, ns, opts))
		},
		PatchNode: func(ctx context.Context, ns, name string, patch []byte) (*rlarkv1alpha1.Node, error) {
			return resultAs[*rlarkv1alpha1.Node](nodes.patch(ctx, ns, name, patch))
		},
	}
}

// resultAs is a resourceAccessor's result in the type of its resource.
func resultAs[T any](result any, err error) (T, error) {
	typed, _ := result.(T)
	return typed, err
}

func (g *Gateway) robotControlRoutes() stations.ControlRoutes {
	return stations.ControlRoutes{
		NodeStore:  g.nodeStore(),
		Admissions: g.nodeAdmissions,
		AuthorizeNode: func(c *gin.Context, ns, name string) bool {
			return g.authorizeTenantObjectByName(c, "nodes", ns, name)
		},
		Actor:             actorOf,
		IsOperator:        isOperator,
		RespondFailure:    respondFailure,
		RespondWriteError: respondCreateError,
	}
}

func (g *Gateway) robotInstances() stations.RobotInstances {
	return stations.RobotInstances{Station: g.stationClient, ReadMember: g.readStationMember}
}

func (g *Gateway) robotsRoutes() stations.RobotRoutes {
	return stations.RobotRoutes{
		NodeStore: g.nodeStore(),
		TenantScope: func(c *gin.Context) (func(metav1.Object) bool, bool) {
			scope, ok := g.tenantScopeFor(c, "nodes")
			if !ok || scope.admin {
				return nil, ok
			}
			return func(node metav1.Object) bool { return scope.allows(tenant.IDOf(node)) }, true
		},
		Actor:               actorOf,
		RespondRefusal:      respondRefusal,
		ValidateRobot:       g.robotInstances().Validate,
		ValidateMemberRobot: g.robotInstances().ValidateMember,
		ForwardPose:         g.forwardRobotPose,
	}
}

func (g *Gateway) forwardRobotPose(ctx context.Context, agent, node, actor string, body []byte) (*http.Response, error) {
	address := fmt.Sprintf("%s/api/nodeproxy/%s/%s/api/astribot/services/s1u-power/pose",
		strings.TrimSuffix(g.config.ServerAddress, "/"), url.PathEscape(agent), url.PathEscape(node))
	client := &http.Client{Transport: g.serverTransport}
	return postJSON(ctx, client, address, bytes.NewReader(body), map[string]string{"X-Remote-User": actor})
}
