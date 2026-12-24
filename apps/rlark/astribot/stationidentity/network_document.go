package stationidentity

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
)

// NetworkDocuments serves a node its own configuration document for the
// node's own identity, its WireGuard key, with no Pod and no cluster in
// between: a node whose kubelet looks for its control plane where it no
// longer is can start no agent Pod, and the document that says where the
// control plane is now was what only that Pod could fetch.
//
// The node proves it holds the private key without anything being stored for
// it on either side. It names its public key and is given a challenge and a
// public key of the server's made for that challenge alone; its proof is an
// HMAC over the challenge under the X25519 secret of its private key and the
// server's public one. The server keeps no challenge: the private half of
// its key is derived from a secret of this process, the challenge and the
// node's key, so it is made again when the proof arrives. A challenge is
// given for any key, so the answer does not say which keys are nodes; a
// process started since gives another, and the node asks again.
type NetworkDocuments struct {
	Client   dynamic.Interface
	Enrolled *KeyIndex
	Admitted *KeyIndex
	Now      func() time.Time

	secret [32]byte
}

func NewNetworkDocuments(client dynamic.Interface, enrolled *KeyIndex) *NetworkDocuments {
	d := &NetworkDocuments{Client: client, Enrolled: enrolled, Admitted: AdmittedKeys(client), Now: time.Now}
	_, _ = rand.Read(d.secret[:]) // crypto/rand does not fail
	return d
}

func (d *NetworkDocuments) ServeDocument(w http.ResponseWriter, r *http.Request) {
	var request documentRequest
	if !decodeBody(w, r, &request) || !d.proven(w, request) {
		return
	}
	config, hash, err := d.document(r.Context(), request.PublicKey)
	if err != nil {
		unavailable(w, "network document", err, "network document storage unavailable")
		return
	}
	if config == "" {
		writeError(w, http.StatusNotFound, "no document for this key")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": json.RawMessage(config), "config_hash": hash})
}

// document is the document of the node that holds the key (holder), "" when there is none.
func (d *NetworkDocuments) document(ctx context.Context, key string) (config, hash string, err error) {
	holder, err := d.holder(ctx, key)
	if err != nil || holder == nil || holder.config == "" {
		return "", "", err
	}
	return documentWithRelayToken(ctx, d.Client, holder)
}

// documentWithRelayToken is the holder's document and its hash, with the relay token of its site for a Hub whose
// document has a discovery: the token is kept outside Kubernetes status. The answers to a node's WireGuard key and
// to its agent's Pod token both go through here: agent and gateway store them in one file, and two different
// documents would replace each other there.
func documentWithRelayToken(ctx context.Context, client dynamic.Interface, holder *KeyHolder) (config, hash string, err error) {
	// Decoded no further than needed: what this program does not know of the document stays in it.
	var payload, discovery map[string]json.RawMessage
	if err := json.Unmarshal([]byte(holder.config), &payload); err != nil {
		return "", "", errors.New("stored network document is not an object")
	}
	if json.Unmarshal(payload["discovery"], &discovery) != nil || len(discovery) == 0 {
		return holder.config, holder.configHash, nil
	}
	if holder.hubSite != "" {
		token, err := relayToken(ctx, client, holder.hubSite)
		if err != nil {
			return "", "", err
		}
		if token != "" {
			discovery["relayToken"], _ = json.Marshal(token)
		}
	}
	payload["discovery"], _ = json.Marshal(discovery)
	data, _ := json.Marshal(payload)
	return string(data), hexDigest(data), nil
}

// relayToken is the relay token of a site, "" when its Secret is not there or its Role does not name it: the Hub keeps
// its tunnel without one, and station-controller, which reads the Secrets by the same Role, names what is missing in
// the SiteNetwork's condition GatewayRelayReady.
func relayToken(ctx context.Context, client dynamic.Interface, site string) (string, error) {
	secrets := corev1.SchemeGroupVersion.WithResource("secrets")
	secret, err := client.Resource(secrets).Namespace(v1alpha1.RelayTokenNamespace).Get(ctx, v1alpha1.RelayTokenSecretName(site), metav1.GetOptions{})
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("could not read the Hub's relay token")
	}
	return string(typed[corev1.Secret](secret.Object).Data["token"]), nil
}
