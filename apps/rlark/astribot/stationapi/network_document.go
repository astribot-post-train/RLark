package stationapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sha256hex"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
)

// NetworkDocuments serves a node its own configuration document for its WireGuard key, with no Pod and no cluster in
// between: a node whose kubelet looks for its control plane where it no longer is can start no agent Pod, and the
// document says where the control plane is now. How a node proves its key is in network_proof.go.
type NetworkDocuments struct {
	Client   dynamic.Interface
	Enrolled *stationidentity.KeyIndex
	Admitted *stationidentity.KeyIndex
	Now      func() time.Time

	// secret is what the server's key of each challenge is derived from.
	secret [32]byte
}

func NewNetworkDocuments(client dynamic.Interface, enrolled *stationidentity.KeyIndex) *NetworkDocuments {
	d := &NetworkDocuments{Client: client, Enrolled: enrolled, Admitted: stationidentity.AdmittedKeys(client), Now: time.Now}
	_, _ = rand.Read(d.secret[:]) // crypto/rand does not fail
	return d
}

func (d *NetworkDocuments) ServeDocument(w http.ResponseWriter, r *http.Request) {
	var request nodeapi.KeyProof
	if !decodeBody(w, r, &request) || !d.proven(w, r, request) {
		return
	}
	holder, err := d.holder(r.Context(), request.PublicKey)
	if err != nil {
		unavailable(w, r, "network document", err, "network document storage unavailable")
		return
	}
	if holder == nil {
		writeError(w, r, http.StatusNotFound, "no document for this key")
		return
	}
	config, hash, err := documentWithRelayToken(r.Context(), d.Client, holder)
	if err != nil {
		unavailable(w, r, "network document", err, "network document storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, nodeapi.Document{Config: json.RawMessage(config), ConfigHash: hash})
}

// documentWithRelayToken is the holder's document and its hash, with the relay token of its site, which is kept outside
// Kubernetes status, for a Hub whose document has a discovery. A node's gateway and its agent store their answers in one
// file: both come from here, or two different documents would replace each other there.
func documentWithRelayToken(ctx context.Context, client dynamic.Interface, holder *stationidentity.KeyHolder) (config, hash string, err error) {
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
	return string(data), sha256hex.Of(data), nil
}

// relayToken is the relay token of a site, "" when its Secret is not there or its Role does not name it: the Hub keeps
// its tunnel without one, and station-controller, which reads the Secrets by the same Role, names what is missing in
// the SiteNetwork's condition GatewayRelayReady.
func relayToken(ctx context.Context, client dynamic.Interface, site string) (string, error) {
	secrets := corev1.SchemeGroupVersion.WithResource("secrets")
	secret, err := typedobject.Get[corev1.Secret](ctx, client.Resource(secrets).Namespace(v1alpha1.RelayTokenNamespace), v1alpha1.RelayTokenSecretName(site))
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("could not read the Hub's relay token")
	}
	return string(secret.Data["token"]), nil
}
