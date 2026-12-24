package workflow

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

const (
	// joinKeptFor is how long a join that succeeded is listed.
	joinKeptFor    = 7 * 24 * time.Hour
	joinSweepEvery = time.Hour
)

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

// NodeJoinsOf lists a cluster's joins but the expired ones, running ones first and then the newest.
func NodeJoinsOf(ctx context.Context, kubeClient versioned.Interface, clusterID string) ([]rlarkv1alpha1.NodeJoin, error) {
	ofCluster := metav1.ListOptions{LabelSelector: nodeJoinClusterLabel + "=" + clusterID}
	joins, err := kubeClient.RlinfV1alpha1().NodeJoins().List(ctx, ofCluster)
	if err != nil {
		return nil, err
	}
	items := make([]rlarkv1alpha1.NodeJoin, 0, len(joins.Items))
	for _, j := range joins.Items {
		if !joinExpired(&j) {
			items = append(items, j)
		}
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

// SweepNodeJoins deletes the expired joins of every cluster, now and then every joinSweepEvery.
func (g *Service) SweepNodeJoins(ctx context.Context) {
	wait.UntilWithContext(ctx, func(ctx context.Context) {
		if err := g.deleteExpiredJoins(ctx); err != nil {
			log.FromContext(ctx).WithName("node-join").Error(err, "delete the expired node joins")
		}
	}, joinSweepEvery)
}

func (g *Service) deleteExpiredJoins(ctx context.Context) error {
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	joins, err := client.List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	var failed []error
	for _, j := range joins.Items {
		if !joinExpired(&j) {
			continue
		}
		if err := client.Delete(ctx, j.Name, deleteAsRead(&j)); err != nil && !apierrors.IsNotFound(err) {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// joinExpired is whether the join succeeded more than joinKeptFor ago.
func joinExpired(j *rlarkv1alpha1.NodeJoin) bool {
	finished := stageOf(j.Status.Stages, joinStages[len(joinStages)-1]).FinishedAt
	return j.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded && finished != nil && time.Since(finished.Time) > joinKeptFor
}
