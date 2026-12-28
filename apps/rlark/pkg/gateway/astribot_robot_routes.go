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
	"k8s.io/apimachinery/pkg/types"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func (g *Gateway) registerRobotRoutes(nodes gin.IRouter) {
	g.robotControlRoutes().Register(nodes, requireOperator())
	nodes.POST("/:name/machine-restart", requireAdmin(), g.handleMachineRestart)
	nodes.PUT("/:name/robot-holder", requireOperator(), g.handleSetRobotHolder)
	g.registerStationCameraRoutes(nodes)
}

func (g *Gateway) nodeStore() stations.NodeStore {
	return stations.NodeStore{
		GetNode: func(ctx context.Context, ns, name string) (*rlarkv1alpha1.Node, error) {
			return g.kubeClient.RlinfV1alpha1().Nodes(ns).Get(ctx, name, metav1.GetOptions{})
		},
		ListNodes: func(ctx context.Context, ns string, opts metav1.ListOptions) (*rlarkv1alpha1.NodeList, error) {
			return g.kubeClient.RlinfV1alpha1().Nodes(ns).List(ctx, opts)
		},
		PatchNode: func(ctx context.Context, ns, name string, patch []byte) (*rlarkv1alpha1.Node, error) {
			return g.kubeClient.RlinfV1alpha1().Nodes(ns).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
		},
	}
}

func (g *Gateway) robotControlRoutes() stations.ControlRoutes {
	var calibrations stations.CalibrationStore
	if g.dbClient != nil {
		calibrations = g.dbClient
	}
	return stations.ControlRoutes{
		NodeStore:    g.nodeStore(),
		Calibrations: calibrations,
		Admissions:   g.nodeAdmissions,
		AuthorizeNode: func(c *gin.Context, ns, name string) bool {
			return g.authorizeTenantObjectByName(c, "nodes", ns, name)
		},
		Actor:        actorOf,
		IsOperator:   isOperator,
		RespondError: respondErr,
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
		Actor:        actorOf,
		RespondError: respondErr,
		ValidateRobot: func(ctx context.Context, node *rlarkv1alpha1.Node, uid string) error {
			if err := g.robotInstances().Validate(ctx, node, uid); err != nil {
				return err
			}
			return g.robotInstances().ValidateMember(ctx, node.Namespace, node.Name, uid)
		},
		ForwardPose: g.forwardRobotPose,
	}
}

func (g *Gateway) forwardRobotPose(ctx context.Context, agent, node, actor string, body []byte) (*http.Response, error) {
	address := fmt.Sprintf("%s/api/nodeproxy/%s/%s/api/astribot/services/s1u-power/pose",
		strings.TrimSuffix(g.config.ServerAddress, "/"), url.PathEscape(agent), url.PathEscape(node))
	client := &http.Client{Transport: g.serverTransport}
	return postJSON(ctx, client, address, bytes.NewReader(body), map[string]string{"X-Remote-User": actor})
}
