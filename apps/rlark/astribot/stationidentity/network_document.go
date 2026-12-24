package stationidentity

import (
	"context"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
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

const documentChallengeLife = time.Minute

type documentRequest struct {
	PublicKey string `json:"public_key"`
	Challenge string `json:"challenge,omitempty"`
	Proof     string `json:"proof,omitempty"`
}

// serverKey is the server's key for one challenge of one node.
func (d *NetworkDocuments) serverKey(challenge, publicKey []byte) *ecdh.PrivateKey {
	// Neither call fails for these lengths.
	seed, _ := hkdf.Key(sha256.New, d.secret[:], nil, "rlark station network document challenge"+string(challenge)+string(publicKey), 32)
	key, _ := ecdh.X25519().NewPrivateKey(seed)
	return key
}

// proven says whether the request proves its public key; if not, it has
// answered the request, with a challenge.
func (d *NetworkDocuments) proven(w http.ResponseWriter, request documentRequest) bool {
	publicKey, valid := wireguardKey(request.PublicKey)
	if !valid {
		writeError(w, http.StatusBadRequest, "public_key must be a WireGuard public key")
		return false
	}
	now := d.Now()
	challenge, _ := base64.StdEncoding.DecodeString(request.Challenge)
	proof, _ := base64.StdEncoding.DecodeString(request.Proof)
	if d.proves(publicKey, challenge, proof, now) {
		return true
	}
	// Also the answer to a proof that is wrong, too old or for the
	// challenge of another process: the node starts over with this one.
	challenge = binary.BigEndian.AppendUint64(nil, uint64(now.Unix()))
	challenge = append(challenge, make([]byte, 16)...)
	_, _ = rand.Read(challenge[8:])
	writeJSON(w, http.StatusUnauthorized, map[string]string{
		"challenge":  base64.StdEncoding.EncodeToString(challenge),
		"server_key": base64.StdEncoding.EncodeToString(d.serverKey(challenge, publicKey).PublicKey().Bytes()),
	})
	return false
}

// proves says whether proof is the one the holder of the key's private half makes for a challenge that is still good.
func (d *NetworkDocuments) proves(publicKey, challenge, proof []byte, now time.Time) bool {
	if len(challenge) != 24 || now.Sub(time.Unix(int64(binary.BigEndian.Uint64(challenge)), 0)) > documentChallengeLife {
		return false
	}
	node, _ := ecdh.X25519().NewPublicKey(publicKey)
	shared, err := d.serverKey(challenge, publicKey).ECDH(node)
	if err != nil {
		// A key of low order has no secret with anyone: it proves nothing.
		return false
	}
	mac := hmac.New(sha256.New, shared)
	mac.Write([]byte(nodeapi.ProofLabel))
	mac.Write(challenge)
	return hmac.Equal(mac.Sum(nil), proof)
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
	if holder == nil || err != nil {
		return "", "", err
	}
	if holder.config == "" {
		return "", "", nil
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

// relayToken is the relay token of a site, "" when its Secret is not there or not among those this API may read: the
// Hub keeps its tunnel without one, and the SiteNetwork's condition GatewayRelayReady names the Secret.
func relayToken(ctx context.Context, client dynamic.Interface, site string) (string, error) {
	secrets := corev1.SchemeGroupVersion.WithResource("secrets")
	secret, err := client.Resource(secrets).Namespace("default").Get(ctx, "station-relay-token-"+site, metav1.GetOptions{})
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("could not read the Hub's relay token")
	}
	return string(typed[corev1.Secret](secret.Object).Data["token"]), nil
}

// holder is what holds the document of the node with the key: its enrollment, or else the admission the machine
// redeemed and has not yet enrolled from; nil, none.
func (d *NetworkDocuments) holder(ctx context.Context, key string) (*KeyHolder, error) {
	enrollment, err := d.enrollment(ctx, key)
	if err != nil {
		return nil, err
	}
	if enrollment == nil {
		admitted, err := d.Admitted.Lookup(ctx, key)
		return admitted[key], err
	}
	// The key may have left the enrollment since it was listed.
	if enrollment.Status.PublicKey != key {
		return nil, nil
	}
	return enrolledHolder(enrollment), nil
}

// enrollment is the enrollment the index has for the key, as it is now; nil when it is not Enrolled any more.
func (d *NetworkDocuments) enrollment(ctx context.Context, key string) (*v1alpha1.NetworkEnrollment, error) {
	enrolled, err := d.Enrolled.Lookup(ctx, key)
	if err != nil || enrolled[key] == nil {
		return nil, err
	}
	indexed := enrolled[key]
	object, err := d.Client.Resource(NetworkEnrollmentGVR).Namespace(indexed.namespace).Get(ctx, indexed.name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	enrollment := typed[v1alpha1.NetworkEnrollment](object.Object)
	if enrollment.Status.Phase != v1alpha1.NetworkEnrollmentEnrolled {
		return nil, nil
	}
	return enrollment, nil
}
