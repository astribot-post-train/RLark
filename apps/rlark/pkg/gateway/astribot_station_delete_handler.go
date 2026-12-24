package gateway

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// handleDeleteStation answers DELETE /api/v1/station/stations/:name?cluster_id=: the site node's record (its
// NetworkEnrollment) is deleted when its node was removed (retired), when another Node reports under the name
// (Conflict), or when the node does not report (is not Bound) and RLark has no Node of the name. It is deleted as it
// was read: one that changed meanwhile answers 409. A record that is gone already is deleted: the request can be
// made again.
func (g *Gateway) handleDeleteStation(c *gin.Context) {
	clusterID, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	ctx, name := c.Request.Context(), c.Param("name")
	resource := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	raw, err := resource.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		c.Status(http.StatusOK)
		return
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Station API request failed")
		return
	}
	if stations.HasNodeUIDConflict(raw) {
		respondError(c, http.StatusConflict, CodeResourceConflict, "use the UID-bound action to clear this conflicting enrollment")
		return
	}
	record, err := fromUnstructured[stationv1alpha1.NetworkEnrollment](raw)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Station API request failed")
		return
	}
	if refused := g.stationInUse(ctx, &record); refused != nil {
		respondRefusal(c, refused)
		return
	}
	uid, version := record.UID, record.ResourceVersion
	err = resource.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version}})
	if apierrors.IsConflict(err) {
		respondError(c, http.StatusConflict, CodeResourceConflict, "the record changed while it was being deleted: look at it again")
		return
	}
	if err != nil && !apierrors.IsNotFound(err) {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Station API request failed")
		return
	}
	log.FromContext(ctx).WithName("audit").Info("site node", "action", "delete", "actor", c.GetString(authSubjectKey), "cluster", clusterID, "node", name)
	c.Status(http.StatusOK)
}

// stationInUse refuses to delete the record of a node that is in its cluster; nil when the record may go.
func (g *Gateway) stationInUse(ctx context.Context, record *stationv1alpha1.NetworkEnrollment) *refusal {
	phase := stations.EnrollmentPhase(record)
	if record.Spec.Retired || phase == "Conflict" {
		return nil
	}
	_, err := g.stationClient.Resource(siteNodeGVR).Namespace(record.Namespace).Get(ctx, record.Name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return refuseUnavailable("Station API request failed")
	}
	if err == nil || phase == "Bound" {
		return refuseConflict("the node is in the cluster: remove it first")
	}
	return nil
}

// handleForgetConflictingStation clears only the selected enrollment instance.
func (g *Gateway) handleForgetConflictingStation(c *gin.Context) {
	clusterID, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	uid := c.Query("record_uid")
	if uid == "" || len(uid) > 128 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "record_uid is required")
		return
	}
	ctx, name := c.Request.Context(), c.Param("name")
	resource := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	err := stations.ForgetConflictingEnrollment(ctx, resource, name, types.UID(uid))
	switch {
	case errors.Is(err, stations.ErrEnrollmentChanged):
		respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
	case err != nil:
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Station API request failed")
	default:
		log.FromContext(ctx).WithName("audit").Info("site node", "action", "forget-conflict", "actor", c.GetString(authSubjectKey), "cluster", clusterID, "node", name, "recordUID", uid)
		c.Status(http.StatusOK)
	}
}
