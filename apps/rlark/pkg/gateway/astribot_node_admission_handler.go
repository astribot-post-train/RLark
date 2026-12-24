package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/workflow"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	maxNodeAdmissionRequestBytes = 16 * 1024
)

// decodeOneJSON reads a request body that is one JSON object of into's fields, at most limit bytes (or nothing,
// when emptyAllowed). On failure it has answered.
func decodeOneJSON(c *gin.Context, limit int64, into any, emptyAllowed bool) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(into)
	if err == io.EOF && emptyAllowed {
		return true
	}
	var trailing any
	if err != nil || decoder.Decode(&trailing) != io.EOF {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "the request must be one JSON object of the documented fields")
		return false
	}
	return true
}

// siteNetwork is the SiteNetwork; a missing one is a NotFound error.
func (g *Gateway) siteNetwork(ctx context.Context) (*unstructured.Unstructured, error) {
	return g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(machineNamespace).Get(ctx, "default", metav1.GetOptions{})
}

// handleListNodeAdmissions answers GET /api/v1/station/node-admissions?cluster_id=:
// every admission of a cluster, newest code first.
func (g *Gateway) handleListNodeAdmissions(c *gin.Context) {
	clusterID, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	resource := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace)
	admissions, err := typedobject.List[stationv1alpha1.NodeAdmission](c.Request.Context(), resource, metav1.ListOptions{})
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeAdmission request failed")
		return
	}
	joins, err := workflow.NodeJoinsOf(c.Request.Context(), g.kubeClient, clusterID)
	if err != nil {
		respondKubeError(c, "list node joins: "+err.Error(), err)
		return
	}
	joinByNode := indexNodeJoins(joins)
	now := time.Now()
	items := make([]nodeadmission.View, 0, len(admissions))
	for i := range admissions {
		view := nodeadmission.ViewOf(&admissions[i], now)
		if j, found := joinByNode[view.NodeName]; found {
			view.JoinPhase, view.JoinStage = string(j.Status.Phase), j.Status.Stage
		}
		items = append(items, view)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IssuedAt != items[j].IssuedAt {
			return items[i].IssuedAt > items[j].IssuedAt
		}
		return items[i].NodeName < items[j].NodeName
	})
	_, hasLimit := c.GetQuery("limit")
	_, hasContinue := c.GetQuery("continue")
	if hasLimit || hasContinue {
		options, ok := pageOptions(c, 200)
		if !ok {
			return
		}
		offset, err := strconv.Atoi(cmp.Or(options.Continue, "0"))
		if err != nil || offset < 0 {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid continue")
			return
		}
		start := min(offset, len(items))
		end := min(start+int(options.Limit), len(items))
		next := ""
		if end < len(items) {
			next = strconv.Itoa(end)
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"items": items[start:end], "continue": next, "totalMatched": len(items)})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func indexNodeJoins(joins []rlarkv1alpha1.NodeJoin) map[string]rlarkv1alpha1.NodeJoin {
	byNode := make(map[string]rlarkv1alpha1.NodeJoin, len(joins))
	for _, join := range joins {
		byNode[join.Spec.NodeName] = join
	}
	return byNode
}

// handleIssueNodeAdmission answers POST /api/v1/station/node-admissions: it admits a
// machine as the named node and answers the code once. A node that has an
// admission keeps it, as what declares its tunnel address; a new code for it
// replaces what the admission declares and opens it again.
func (g *Gateway) handleIssueNodeAdmission(c *gin.Context) {
	var request nodeadmission.IssueRequest
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	namespace, err := g.stationNamespace(c, request.ClusterID)
	if err != nil {
		return
	}
	issued, refused := g.admissionService().Issue(c.Request.Context(), c.GetString(authSubjectKey), namespace, &request, nil)
	if refused != nil {
		respondAdmissionError(c, refused)
		return
	}
	status := http.StatusOK
	if issued.Created {
		status = http.StatusCreated
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, issued)
}

func (g *Gateway) admissionService() nodeadmission.Service {
	return nodeadmission.Service{Client: g.stationClient, Bootstrap: g.stationBootstrap}
}

func respondAdmissionError(c *gin.Context, refused *nodeadmission.Error) {
	code := map[nodeadmission.Refusal]string{
		nodeadmission.Invalid:     CodeInvalidRequest,
		nodeadmission.Conflict:    CodeResourceConflict,
		nodeadmission.Unavailable: CodeUpstreamUnavailable,
	}[refused.Refusal]
	respondError(c, refused.HTTPStatus(), code, refused.Error())
}

// handleReissueNodeAdmission answers POST /api/v1/station/node-admissions/:name/reissue:
// a new code for what the admission declares; the earlier code stops working.
func (g *Gateway) handleReissueNodeAdmission(c *gin.Context) {
	var request nodeadmission.ReissueRequest
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, true) {
		return
	}
	ttl, err := nodeadmission.JoinCodeTTL(request.TTLSeconds)
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	}
	admission, ok := g.existingNodeAdmission(c)
	if !ok {
		return
	}
	issued, refused := g.admissionService().Reissue(c.Request.Context(), c.GetString(authSubjectKey), admission, ttl)
	if refused != nil {
		respondAdmissionError(c, refused)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, issued)
}

// handleRevokeNodeAdmission answers POST /api/v1/station/node-admissions/:name/revoke:
// the code stops working now: its expiry is set to now, which Station API and
// station-controller already treat as the end of the code. A code a machine
// has redeemed is that machine's; it is not withdrawn here.
func (g *Gateway) handleRevokeNodeAdmission(c *gin.Context) {
	admission, ok := g.existingNodeAdmission(c)
	if !ok {
		return
	}
	view, refused := g.admissionService().Revoke(c.Request.Context(), c.GetString(authSubjectKey), admission)
	if refused != nil {
		respondAdmissionError(c, refused)
		return
	}
	c.JSON(http.StatusOK, gin.H{"admission": view})
}

func (g *Gateway) existingNodeAdmission(c *gin.Context) (*stationv1alpha1.NodeAdmission, bool) {
	_, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return nil, false
	}
	resource := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace)
	admission, err := typedobject.Get[stationv1alpha1.NodeAdmission](c.Request.Context(), resource, c.Param("name"))
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "node admission not found")
		return nil, false
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeAdmission request failed")
		return nil, false
	}
	return &admission, true
}
