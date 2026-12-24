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

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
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
	d := &NetworkDocuments{Client: client, Enrolled: enrolled, Admitted: AdmittedKeys(client)}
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
	now := clock(d.Now)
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

func (d *NetworkDocuments) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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

// document is the document of the node that holds the key (holder).
func (d *NetworkDocuments) document(ctx context.Context, key string) (config, hash string, err error) {
	holder, err := d.holder(ctx, key)
	if holder == nil || err != nil {
		return "", "", err
	}
	config, hash = nestedString(holder, "status", "config"), nestedString(holder, "status", "configHash")
	if config == "" {
		return config, hash, nil
	}
	return withGatewayRelayToken(ctx, d.Client, holder, config, hash)
}

// withGatewayRelayToken gives a document with a discovery the relay token of
// its Hub, which is kept outside Kubernetes status. The answers to a node's
// WireGuard key and to its agent's Pod token both go through here: agent and
// gateway store them in one file, and two different documents would replace
// each other there.
func withGatewayRelayToken(ctx context.Context, client dynamic.Interface, holder *unstructured.Unstructured, config, hash string) (string, string, error) {
	// Decoded no further than needed: what this program does not know of the document stays in it.
	var payload, discovery map[string]json.RawMessage
	if err := json.Unmarshal([]byte(config), &payload); err != nil {
		return "", "", errors.New("stored network document is not an object")
	}
	if json.Unmarshal(payload["discovery"], &discovery) != nil || len(discovery) == 0 {
		return config, hash, nil
	}
	token, err := relayToken(ctx, client, holder)
	if err != nil {
		return "", "", err
	}
	if token != "" {
		discovery["relayToken"], _ = json.Marshal(token)
	}
	payload["discovery"], _ = json.Marshal(discovery)
	data, _ := json.Marshal(payload)
	return string(data), hexDigest(data), nil
}

// relayToken is the relay token of an enrolled Hub's site; "" for any other node, and for a site whose token is not
// there or not among those this API may read.
func relayToken(ctx context.Context, client dynamic.Interface, holder *unstructured.Unstructured) (string, error) {
	site := nestedString(holder, "status", "site")
	if holder.GetKind() != "NetworkEnrollment" || nestedString(holder, "status", "role") != "Hub" || site == "" {
		return "", nil
	}
	secrets := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	secret, err := client.Resource(secrets).Namespace("default").Get(ctx, "station-relay-token-"+site, metav1.GetOptions{})
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("could not read the Hub's relay token")
	}
	token, _ := base64.StdEncoding.DecodeString(nestedString(secret, "data", "token")) // the API server's own encoding
	return string(token), nil
}

// holder is the object whose document is the node's that holds the key: its enrollment, or else the admission
// the machine redeemed and has not yet enrolled from; nil, none.
func (d *NetworkDocuments) holder(ctx context.Context, key string) (*unstructured.Unstructured, error) {
	holder, err := d.enrollment(ctx, key)
	if err != nil {
		return nil, err
	}
	if holder == nil {
		admitted, err := d.Admitted.Lookup(ctx, key)
		if err != nil {
			return nil, err
		}
		holder = admitted[key]
	}
	// The key may have left the object since it was listed.
	if holder == nil || nestedString(holder, "status", "publicKey") != key {
		return nil, nil
	}
	return holder, nil
}

// enrollment is the enrollment the index has for the key, as it is now; nil when it is not Enrolled any more.
func (d *NetworkDocuments) enrollment(ctx context.Context, key string) (*unstructured.Unstructured, error) {
	enrolled, err := d.Enrolled.Lookup(ctx, key)
	if err != nil || enrolled[key] == nil {
		return nil, err
	}
	indexed := enrolled[key]
	current, err := d.Client.Resource(NetworkEnrollmentGVR).Namespace(indexed.GetNamespace()).Get(ctx, indexed.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !isEnrolled(current) {
		return nil, nil
	}
	return current, nil
}
