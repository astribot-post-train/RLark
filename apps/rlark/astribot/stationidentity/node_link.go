package stationidentity

import (
	"encoding/json"
	"log"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// nodeLinkLimit bounds one record: ten actions with their results take 2-3 KiB, and all of a Node's annotations
// together may not exceed 256 KiB.
const nodeLinkLimit = 8 << 10

type nodeLinkRequest struct {
	documentRequest
	Link nodeapi.Link `json:"link"`
}

// ServeLink takes an enrolled node's link record for its WireGuard key and keeps it on the node's RLark Node
// (annotation rlark.io/link), so every node kind's record reaches RLark the one way every node asks Station API.
func (d *NetworkDocuments) ServeLink(w http.ResponseWriter, r *http.Request) {
	var request nodeLinkRequest
	if !decodeBody(w, r, &request) || !d.proven(w, request.documentRequest) {
		return
	}
	record, _ := json.Marshal(request.Link)
	if request.Link.State != "up" && request.Link.State != "down" || len(request.Link.Actions) > nodeapi.MaxLinkActions || len(record) > nodeLinkLimit {
		writeError(w, http.StatusBadRequest, "invalid link record")
		return
	}
	holder, err := d.holder(r.Context(), request.PublicKey)
	if err != nil {
		log.Printf("node link: %v", err)
		writeError(w, http.StatusServiceUnavailable, "network document storage unavailable")
		return
	}
	// An admitted machine that has not enrolled has no RLark Node yet.
	if holder == nil || holder.GetKind() != "NetworkEnrollment" {
		writeError(w, http.StatusNotFound, "no enrolled node for this key")
		return
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{rlarkv1alpha1.NodeLinkAnnotation: string(record)}}})
	_, err = d.Client.Resource(rlarkNodeGVR).Namespace(holder.GetNamespace()).Patch(r.Context(), holder.GetName(), types.MergePatchType, patch, metav1.PatchOptions{})
	switch {
	case apierrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "no RLark Node of this name")
	case err != nil:
		log.Printf("node link of %s/%s: %v", holder.GetNamespace(), holder.GetName(), err)
		writeError(w, http.StatusServiceUnavailable, "RLark Node unavailable")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
