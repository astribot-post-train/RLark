package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

const (
	roleOperator       = "operator"
	CodeRobotClaimBusy = "ROBOT_CLAIM_BUSY"
)

func isOperator(c *gin.Context) bool {
	role := c.GetString(authRoleKey)
	return role == roleAdmin || role == roleOperator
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
			result, err := nodes.get(ctx, ns, name, metav1.GetOptions{})
			if err != nil {
				return nil, err
			}
			return result.(*rlarkv1alpha1.Node), nil
		},
		ListNodes: func(ctx context.Context, ns string, opts metav1.ListOptions) (*rlarkv1alpha1.NodeList, error) {
			result, err := nodes.list(ctx, ns, opts)
			if err != nil {
				return nil, err
			}
			return result.(*rlarkv1alpha1.NodeList), nil
		},
		PatchNode: func(ctx context.Context, ns, name string, patch []byte) (*rlarkv1alpha1.Node, error) {
			result, err := nodes.patch(ctx, ns, name, patch)
			if err != nil {
				return nil, err
			}
			return result.(*rlarkv1alpha1.Node), nil
		},
	}
}

func actorOf(c *gin.Context) string { return c.GetString(authSubjectKey) }

func (g *Gateway) robotControlRoutes() stations.ControlRoutes {
	return stations.ControlRoutes{
		NodeStore: g.nodeStore(),
		Admissions: func(ns string) dynamic.ResourceInterface {
			return g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(ns)
		},
		AuthorizeNode: func(c *gin.Context, ns, name string) bool {
			return g.authorizeTenantObjectByName(c, "nodes", ns, name)
		},
		Actor:                   actorOf,
		IsOperator:              isOperator,
		RespondError:            respondStationError,
		RespondErrorWithDetails: respondStationErrorWithDetails,
		RespondKubeError:        respondKubeError,
		RespondWriteError:       respondCreateError,
	}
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
		RespondError:        respondStationError,
		ValidateRobot:       g.validateRollCallRobot,
		ValidateMemberRobot: g.validateRollCallMember,
		ForwardPose:         g.forwardRobotPose,
	}
}

func (g *Gateway) validateRollCallRobot(ctx context.Context, node *rlarkv1alpha1.Node, uid string) error {
	resource := rlarkv1alpha1.GroupVersion.WithResource("nodes").GroupResource()
	conflict := func() error {
		return apierrors.NewConflict(resource, node.Name, errors.New("site node no longer matches this robot instance"))
	}
	if uid == "" || string(node.Status.KubernetesNodeUID) != uid || node.GetDeletionTimestamp() != nil ||
		node.Labels["rlark.io/robot-model"] == "" {
		return conflict()
	}
	record, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(node.Namespace), node.Name)
	if err != nil {
		return err
	}
	phase := stationPhase(&record)
	clusterID := record.Spec.ClusterID
	if record.Spec.NodeUID != uid || record.GetDeletionTimestamp() != nil ||
		phase == "Retired" || phase == "Conflict" || len(validation.IsDNS1123Subdomain(clusterID)) != 0 {
		return conflict()
	}
	cluster, err := typedobject.Get[rlarkv1alpha1.Cluster](ctx, g.stationClient.Resource(stationidentity.RLarkClusterGVR), clusterID)
	if err != nil {
		return err
	}
	if cluster.GetDeletionTimestamp() != nil || cluster.Spec.AgentNamespace != node.Namespace {
		return conflict()
	}
	return nil
}

func (g *Gateway) validateRollCallMember(ctx context.Context, namespace, name, uid string) error {
	agent, ok := strings.CutPrefix(namespace, apis.RLarkAgentNamespacePrefix)
	if !ok || len(validation.IsDNS1123Label(agent)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return apierrors.NewBadRequest("invalid member node identity")
	}
	node, status, err := stations.MemberReader(g.readStationMember).NodeMetadata(ctx, agent, name)
	if status == http.StatusNotFound {
		return apierrors.NewNotFound(corev1.Resource("nodes"), name)
	}
	if err != nil {
		return fmt.Errorf("member node is unavailable: %w", err)
	}
	if node.Name != name || string(node.UID) != uid || node.DeletionTimestamp != nil {
		return apierrors.NewConflict(corev1.Resource("nodes"), name, errors.New("member node identity does not match the site node record"))
	}
	return nil
}

func (g *Gateway) forwardRobotPose(ctx context.Context, agent, node, actor string, body []byte) (*http.Response, error) {
	address := fmt.Sprintf("%s/api/nodeproxy/%s/%s/api/astribot/services/s1u-power/pose",
		strings.TrimSuffix(g.config.ServerAddress, "/"), url.PathEscape(agent), url.PathEscape(node))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Remote-User", actor)
	return (&http.Client{Transport: g.serverTransport}).Do(req)
}
