package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

type nodeAgentsRequest struct {
	Enabled      *bool             `json:"enabled"`
	Image        string            `json:"image"`
	NodeSelector map[string]string `json:"nodeSelector"`
	// Rollout is how the node Agents are replaced; absent, the defaults of RolloutPolicy.
	Rollout *rlarkv1alpha1.RolloutPolicy `json:"rollout"`
}

func (r nodeAgentsRequest) validate() error {
	// A missing enabled would silently mean "remove every node Agent".
	if r.Enabled == nil {
		return errors.New("enabled is required")
	}
	if *r.Enabled && r.Image == "" {
		return errors.New("image is required: the node Agents' image is declared with them")
	}
	if r.Rollout != nil {
		if r.Rollout.Canary != nil && *r.Rollout.Canary < 1 {
			return errors.New("rollout.canary must be a positive integer")
		}
		if _, err := r.Rollout.Unavailable(100); err != nil {
			return fmt.Errorf("rollout.maxUnavailable must be an integer or a percentage: %w", err)
		}
	}
	if r.NodeSelector != nil && len(r.NodeSelector) == 0 {
		return errors.New("nodeSelector must not be empty: omit it to select rlark.io/enabled=true")
	}
	return metav1validation.ValidateLabels(r.NodeSelector, field.NewPath("nodeSelector")).ToAggregate()
}

// setClusterNodeAgents replaces spec.nodeAgents. The cluster Agent then keeps (or removes) the cluster's
// node Agent DaemonSet; an omitted nodeSelector takes the CRD default rlark.io/enabled=true. The node Agents'
// image is declared here and nowhere else.
func (g *Gateway) setClusterNodeAgents(c *gin.Context) {
	var request nodeAgentsRequest
	err := c.ShouldBindJSON(&request)
	if err == nil {
		err = request.validate()
	}
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	}
	g.updateCluster(c, func(cluster *rlarkv1alpha1.Cluster) error {
		cluster.Spec.NodeAgents = &rlarkv1alpha1.ClusterNodeAgents{
			Enabled: *request.Enabled, Image: request.Image, NodeSelector: request.NodeSelector, Rollout: request.Rollout,
		}
		return nil
	})
}

// setClusterDisplayName sets or, with an empty name, clears spec.displayName. The
// name is unique among the Clusters' display names and IDs, so that a name on
// screen stands for one cluster; the cluster's ID never changes.
func (g *Gateway) setClusterDisplayName(c *gin.Context) {
	displayName, ok := validateDisplayName(c)
	if !ok {
		return
	}
	displayNameMu.Lock()
	defer displayNameMu.Unlock()
	g.setClusterField(c, "cluster display name", displayName, func(cluster *rlarkv1alpha1.Cluster) (string, error) {
		was := cluster.Spec.DisplayName
		if displayName != "" {
			others, err := g.otherClusterNames(c.Request.Context(), cluster.Name)
			if err != nil {
				return was, err
			}
			if err := displayNameFree(displayName, others); err != nil {
				return was, err
			}
		}
		cluster.Spec.DisplayName = displayName
		return was, nil
	})
}

func (g *Gateway) otherClusterNames(ctx context.Context, clusterID string) ([]shownNames, error) {
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var others []shownNames
	for _, other := range clusters.Items {
		if other.Name != clusterID {
			others = append(others, shownNames{id: other.Name, name: other.Name, displayName: strings.TrimSpace(other.Spec.DisplayName)})
		}
	}
	return others, nil
}

// setClusterField updates the Cluster with set, which answers the field's value before, and audits the change.
func (g *Gateway) setClusterField(c *gin.Context, field, now string, set func(*rlarkv1alpha1.Cluster) (string, error)) {
	var was string
	g.updateCluster(c, func(cluster *rlarkv1alpha1.Cluster) (err error) {
		was, err = set(cluster)
		return err
	})
	log.FromContext(c.Request.Context()).WithName("audit").Info(field, "action", "set", "actor", c.GetString(authSubjectKey),
		"cluster", c.Param("cluster_id"), "was", was, "now", now, "set", c.Writer.Status() == http.StatusOK)
}

// setClusterType sets the Cluster's type (provisioning.ClusterTypeLabel).
func (g *Gateway) setClusterType(c *gin.Context) {
	var request struct {
		ClusterType string `json:"clusterType"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || !provisioning.ValidClusterType(request.ClusterType) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "clusterType must be gpu or robot")
		return
	}
	g.setClusterField(c, "cluster type", request.ClusterType, func(cluster *rlarkv1alpha1.Cluster) (string, error) {
		was := cluster.Labels[provisioning.ClusterTypeLabel]
		metav1.SetMetaDataLabel(&cluster.ObjectMeta, provisioning.ClusterTypeLabel, request.ClusterType)
		return was, nil
	})
}

// clusterCityAnnotation is where a cluster is, on the Cluster: the key a Node's own place uses, so its nodes show the
// cluster's place unless one says otherwise.
const clusterCityAnnotation = "rlark.io/city"

// setClusterLocation sets or, with an empty one, clears where the cluster is.
func (g *Gateway) setClusterLocation(c *gin.Context) {
	var request struct {
		Location string `json:"location"`
	}
	if !bindJSON(c, &request) {
		return
	}
	location := strings.TrimSpace(request.Location)
	g.setClusterField(c, "cluster location", location, func(cluster *rlarkv1alpha1.Cluster) (string, error) {
		was := cluster.Annotations[clusterCityAnnotation]
		if location == "" {
			delete(cluster.Annotations, clusterCityAnnotation)
		} else {
			metav1.SetMetaDataAnnotation(&cluster.ObjectMeta, clusterCityAnnotation, location)
		}
		return was, nil
	})
}

// AstribotClusterInfo is what the site adds to ClusterInfo.
type AstribotClusterInfo struct {
	// DisplayName is spec.displayName as the administrator set it; absent when unset. The official Name is what the
	// cluster is shown as: its display name, else its ID.
	DisplayName string `json:"displayName,omitempty"`
	// NodeAgents is the declared node Agents of the cluster (spec.nodeAgents); absent when never declared.
	NodeAgents *rlarkv1alpha1.ClusterNodeAgents `json:"nodeAgents,omitempty"`
	// ClusterType is the Cluster's label rlark.io/cluster-type: gpu or robot; absent when never set.
	ClusterType string `json:"clusterType,omitempty"`
}

func setAstribotClusterInfo(info *ClusterInfo, cluster rlarkv1alpha1.Cluster) {
	info.NodeAgents = cluster.Spec.NodeAgents
	info.ClusterType = cluster.Labels[provisioning.ClusterTypeLabel]
	if location := cluster.Annotations[clusterCityAnnotation]; location != "" {
		info.Location = location
	}
	if displayName := strings.TrimSpace(cluster.Spec.DisplayName); displayName != "" {
		info.Name = displayName
		info.DisplayName = displayName
	}
}
