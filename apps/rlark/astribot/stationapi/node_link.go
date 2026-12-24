package stationapi

import (
	"context"
	"encoding/json"
	"net/http"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/keyindex"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// nodeLinkLimit bounds one record: ten actions with their results take 2-3 KiB, and all of a Node's annotations
// together may not exceed 256 KiB.
const nodeLinkLimit = 8 << 10

// nodeLink takes an enrolled node's link record for its WireGuard key and keeps it on the node's RLark Node
// (annotation rlark.io/link), so every node kind's record reaches RLark the one way every node asks Station API.
func (a *API) nodeLink(w http.ResponseWriter, r *http.Request) {
	var request nodeapi.LinkReport
	if !decodeBody(w, r, &request) || !a.Keys.proven(w, r, request.KeyProof) {
		return
	}
	record, _ := json.Marshal(request.Link)
	known := request.Link.State == "up" || request.Link.State == "down"
	if !known || len(request.Link.Actions) > nodeapi.MaxLinkActions || len(record) > nodeLinkLimit {
		writeError(w, r, http.StatusBadRequest, "invalid link record")
		return
	}
	holder := a.Keys.requestHolder(w, r, request.PublicKey, "node link")
	if holder == nil {
		return
	}
	// An admitted machine that has not enrolled has no RLark Node yet.
	if !holder.Enrolled {
		writeError(w, r, http.StatusNotFound, "no enrolled node for this key")
		return
	}
	err := storeLink(r.Context(), a.Keys.Client, holder, record)
	switch {
	case apierrors.IsNotFound(err):
		writeError(w, r, http.StatusNotFound, "no RLark Node of this name")
	case err != nil:
		unavailable(w, r, "node link of "+holder.Namespace+"/"+holder.Name, err, "RLark Node unavailable")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// storeLink puts the record on the RLark Node of the enrolled node.
func storeLink(ctx context.Context, client dynamic.Interface, node *keyindex.Holder, record []byte) error {
	annotations := map[string]string{rlarkv1alpha1.NodeLinkAnnotation: string(record)}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": annotations}})
	nodes := client.Resource(stationresource.RLarkNodeGVR).Namespace(node.Namespace)
	_, err := nodes.Patch(ctx, node.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	return err
}
