package workflow

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	typedrlark "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/typed/rlark.io/v1alpha1"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// joinKeptFor is how long a join that succeeded is listed.
const joinKeptFor = 7 * 24 * time.Hour

// HandleListNodeJoins answers GET /api/v1/station/node-joins?cluster_id=: the cluster's joins, running ones first,
// then the newest.
func (g *Service) HandleListNodeJoins(c *gin.Context) {
	clusterID := c.Query("cluster_id")
	if clusterID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cluster_id is required"})
		return
	}
	items, err := NodeJoinsOf(c.Request.Context(), g.kubeClient, clusterID)
	if err != nil {
		g.http.RespondKubeError(c, "list node joins: "+err.Error(), err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// NodeJoinsOf lists a cluster's joins, running ones first and then the newest, and deletes those that succeeded more
// than joinKeptFor ago.
func NodeJoinsOf(ctx context.Context, kubeClient versioned.Interface, clusterID string) ([]rlarkv1alpha1.NodeJoin, error) {
	client := kubeClient.RlinfV1alpha1().NodeJoins()
	joins, err := client.List(ctx, metav1.ListOptions{LabelSelector: nodeJoinClusterLabel + "=" + clusterID})
	if err != nil {
		return nil, err
	}
	items, err := deleteExpiredJoins(ctx, client, joins.Items)
	if err != nil {
		return nil, err
	}
	running := func(j rlarkv1alpha1.NodeJoin) bool { return j.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning }
	slices.SortStableFunc(items, func(a, b rlarkv1alpha1.NodeJoin) int {
		switch {
		case running(a) && !running(b):
			return -1
		case running(b) && !running(a):
			return 1
		}
		return b.CreationTimestamp.Compare(a.CreationTimestamp.Time)
	})
	return items, nil
}

// deleteExpiredJoins deletes the joins that succeeded more than joinKeptFor ago, and answers the others.
func deleteExpiredJoins(
	ctx context.Context, client typedrlark.NodeJoinInterface, joins []rlarkv1alpha1.NodeJoin,
) ([]rlarkv1alpha1.NodeJoin, error) {
	kept := make([]rlarkv1alpha1.NodeJoin, 0, len(joins))
	for _, j := range joins {
		if j.Status.Phase != rlarkv1alpha1.ClusterProvisionSucceeded || !joinExpired(j.Status.Stages) {
			kept = append(kept, j)
			continue
		}
		if err := client.Delete(ctx, j.Name, deleteAsRead(&j)); err != nil && !apierrors.IsNotFound(err) {
			return nil, err
		}
	}
	return kept, nil
}

// joinExpired is whether the join's last stage ended more than joinKeptFor ago.
func joinExpired(stages []rlarkv1alpha1.ClusterProvisionStage) bool {
	finished := stageOf(stages, joinStages[len(joinStages)-1]).FinishedAt
	return finished != nil && time.Since(finished.Time) > joinKeptFor
}
