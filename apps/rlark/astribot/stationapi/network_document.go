package stationapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/keyindex"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
)

// networkDocument serves a node its own configuration document for its WireGuard key, with no Pod and no cluster in
// between: a node whose kubelet looks for its control plane where it no longer is can start no agent Pod, and the
// document says where the control plane is now.
func (a *API) networkDocument(w http.ResponseWriter, r *http.Request) {
	var request nodeapi.KeyProof
	if !decodeBody(w, r, &request) || !a.Keys.proven(w, r, request) {
		return
	}
	holder := a.Keys.requestHolder(w, r, request.PublicKey, "network document")
	if holder == nil {
		return
	}
	config, hash, err := documentWithRelayToken(r.Context(), a.Keys.Client, holder)
	if err != nil {
		unavailable(w, r, "network document", err, "network document storage unavailable")
		return
	}
	httpjson.Write(w, http.StatusOK, nodeapi.Document{Config: json.RawMessage(config), ConfigHash: hash})
}

// documentWithRelayToken is the holder's document and its hash, with the relay token of its site, which is kept outside
// Kubernetes status, for a Hub whose document has a discovery. A node's gateway and its agent store their answers in one
// file: both come from here, or two different documents would replace each other there.
func documentWithRelayToken(
	ctx context.Context, client dynamic.Interface, holder *keyindex.Holder,
) (config, hash string, err error) {
	// Decoded no further than needed: what this program does not know of the document stays in it.
	var payload, discovery map[string]json.RawMessage
	if err := json.Unmarshal([]byte(holder.Config), &payload); err != nil {
		return "", "", errors.New("stored network document is not an object")
	}
	if json.Unmarshal(payload["discovery"], &discovery) != nil || len(discovery) == 0 {
		return holder.Config, holder.ConfigHash, nil
	}
	if holder.HubSite != "" {
		token, err := relayToken(ctx, client, holder.HubSite)
		if err != nil {
			return "", "", err
		}
		if token != "" {
			discovery["relayToken"], _ = json.Marshal(token)
		}
	}
	payload["discovery"], _ = json.Marshal(discovery)
	data, _ := json.Marshal(payload)
	return string(data), digest.Hex(data), nil
}

// relayToken is the relay token of a site, "" when its Secret is not there, its Role does not name it or it holds no
// valid one: the Hub keeps its tunnel without one, and station-controller, which reads the Secrets by the same Role,
// names what is wrong in the SiteNetwork's condition GatewayRelayReady.
func relayToken(ctx context.Context, client dynamic.Interface, site string) (string, error) {
	secrets := client.Resource(corev1.SchemeGroupVersion.WithResource("secrets")).Namespace(v1alpha1.RelayTokenNamespace)
	secret, err := typedobject.Get[corev1.Secret](ctx, secrets, v1alpha1.RelayTokenSecretName(site))
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("could not read the Hub's relay token")
	}
	if token := string(secret.Data["token"]); tunneldoc.ValidRelayToken(token) {
		return token, nil
	}
	return "", nil
}
