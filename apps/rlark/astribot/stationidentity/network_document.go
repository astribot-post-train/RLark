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
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// keyCache is a map by WireGuard public key, as last listed. Every node asks
// every 30 s, so it is listed once for all of them: again after 30 s, or after
// 5 s when a key is asked for that the map does not have, which is how a node
// that has just enrolled looks.
type keyCache[V any] struct {
	list func(context.Context) (map[string]V, error)
	Now  func() time.Time

	mu     sync.Mutex
	byKey  map[string]V
	listed time.Time
}

// KeyIndex is the objects of one kind by the key in their status; DeclaredKeys
// the nodes the SiteNetwork declares with their key (a new site's machines,
// which have their tunnel before they redeem a code), as "<cluster>/<node>".
type (
	KeyIndex     = keyCache[*unstructured.Unstructured]
	DeclaredKeys = keyCache[string]
)

// Lookup returns the map by key. The map is not written to again.
func (x *keyCache[V]) Lookup(ctx context.Context, keys ...string) (map[string]V, error) {
	now := clock(x.Now)
	x.mu.Lock()
	defer x.mu.Unlock()
	age := now.Sub(x.listed)
	for _, key := range keys {
		if _, found := x.byKey[key]; !found && age > 5*time.Second {
			age = time.Minute
		}
	}
	if age > 30*time.Second {
		byKey, err := x.list(ctx)
		if err != nil {
			return nil, err
		}
		x.byKey, x.listed = byKey, now
	}
	return x.byKey, nil
}

// objectsByKey indexes the objects keep says speak for their key (an
// enrollment that was rejected leaves its key behind).
func objectsByKey(client dynamic.Interface, resource schema.GroupVersionResource, keep func(*unstructured.Unstructured) bool) *KeyIndex {
	return &KeyIndex{list: func(ctx context.Context) (map[string]*unstructured.Unstructured, error) {
		list, err := client.Resource(resource).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		objects := map[string]*unstructured.Unstructured{}
		for i := range list.Items {
			if keep(&list.Items[i]) {
				objects[nestedString(&list.Items[i], "status", "publicKey")] = &list.Items[i]
			}
		}
		return objects, nil
	}}
}

// EnrolledKeys indexes the NetworkEnrollments that are Enrolled.
func EnrolledKeys(client dynamic.Interface) *KeyIndex {
	return objectsByKey(client, NetworkEnrollmentGVR, isEnrolled)
}

func isEnrolled(enrollment *unstructured.Unstructured) bool {
	return nestedString(enrollment, "status", "phase") == "Enrolled"
}

// AdmittedKeys indexes the NodeAdmissions that hold a document: those of
// machines that have redeemed their code and have not enrolled yet.
func AdmittedKeys(client dynamic.Interface) *KeyIndex {
	return objectsByKey(client, NodeAdmissionGVR, func(admission *unstructured.Unstructured) bool {
		return nestedString(admission, "status", "config") != ""
	})
}

// DeclaredNodeKeys indexes the nodes the SiteNetwork declares with their key.
func DeclaredNodeKeys(client dynamic.Interface) *DeclaredKeys {
	return &DeclaredKeys{list: func(ctx context.Context) (map[string]string, error) {
		network, err := ReadSiteNetwork(ctx, client)
		if err != nil {
			return nil, err
		}
		names := map[string]string{}
		for _, node := range typed[v1alpha1.SiteNetwork](network.Object).Spec.Nodes {
			if node.PublicKey != "" {
				names[node.PublicKey] = node.ClusterID + "/" + node.NodeName
			}
		}
		return names, nil
	}}
}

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

const (
	documentChallengeLife = time.Minute
	// DocumentProofLabel begins what the node's proof is an HMAC of; the
	// challenge follows it.
	DocumentProofLabel = "rlark station network document v1"
)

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
	publicKey, err := base64.StdEncoding.DecodeString(request.PublicKey)
	if err != nil || len(publicKey) != 32 {
		writeError(w, http.StatusBadRequest, "public_key must be a WireGuard public key")
		return false
	}
	now := clock(d.Now)
	challenge, _ := base64.StdEncoding.DecodeString(request.Challenge)
	proof, _ := base64.StdEncoding.DecodeString(request.Proof)
	proven := false
	if len(challenge) == 24 && now.Sub(time.Unix(int64(binary.BigEndian.Uint64(challenge)), 0)) <= documentChallengeLife {
		node, _ := ecdh.X25519().NewPublicKey(publicKey)
		// A key of low order has no secret with anyone: it proves nothing.
		if shared, err := d.serverKey(challenge, publicKey).ECDH(node); err == nil {
			mac := hmac.New(sha256.New, shared)
			mac.Write([]byte(DocumentProofLabel))
			mac.Write(challenge)
			proven = hmac.Equal(mac.Sum(nil), proof)
		}
	}
	if !proven {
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
	return true
}

func (d *NetworkDocuments) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var request documentRequest
	if !decodeBody(w, r, &request) || !d.proven(w, request) {
		return
	}
	config, hash, err := d.document(r.Context(), request.PublicKey)
	if err != nil {
		log.Printf("network document: %v", err)
		writeError(w, http.StatusServiceUnavailable, "network document storage unavailable")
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

// withGatewayRelayToken keeps the token outside Kubernetes status. Only an
// enrolled Hub receives it, for its WireGuard key or its agent's Pod token.
// Both answers go through here: agent and gateway store them in one file, and
// two different documents would replace each other there.
func withGatewayRelayToken(ctx context.Context, client dynamic.Interface, holder *unstructured.Unstructured, config, hash string) (string, string, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal([]byte(config), &payload); err != nil {
		return "", "", errors.New("stored network document is not an object")
	}
	var discovery map[string]json.RawMessage
	if raw := payload["discovery"]; len(raw) == 0 || json.Unmarshal(raw, &discovery) != nil {
		return config, hash, nil
	}
	delete(discovery, "relayToken")
	site := nestedString(holder, "status", "site")
	if holder.GetKind() == "NetworkEnrollment" && nestedString(holder, "status", "role") == "Hub" && site != "" {
		secrets := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
		secret, err := client.Resource(secrets).Namespace("default").Get(ctx, "station-relay-token-"+site, metav1.GetOptions{})
		if err == nil {
			if token, err := base64.StdEncoding.DecodeString(nestedString(secret, "data", "token")); err == nil && len(token) > 0 {
				discovery["relayToken"], _ = json.Marshal(string(token))
			}
		} else if !apierrors.IsNotFound(err) && !apierrors.IsForbidden(err) {
			return "", "", errors.New("could not read the Hub's relay token")
		}
	}
	if len(discovery) == 0 {
		delete(payload, "discovery")
	} else {
		payload["discovery"], _ = json.Marshal(discovery)
	}
	data, _ := json.Marshal(payload)
	digest := sha256.Sum256(data)
	return string(data), hex.EncodeToString(digest[:]), nil
}

// holder is the object whose document is the node's that holds the key: its enrollment, read now (the index only
// says which enrollment it is), or else the admission the machine redeemed and has not yet enrolled from; nil, none.
func (d *NetworkDocuments) holder(ctx context.Context, key string) (*unstructured.Unstructured, error) {
	enrolled, err := d.Enrolled.Lookup(ctx, key)
	if err != nil {
		return nil, err
	}
	holder := enrolled[key]
	if holder != nil {
		holder, err = d.Client.Resource(NetworkEnrollmentGVR).Namespace(holder.GetNamespace()).Get(ctx, holder.GetName(), metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, err
		}
	}
	if holder == nil || err != nil || !isEnrolled(holder) {
		admitted, err := d.Admitted.Lookup(ctx, key)
		if err != nil {
			return nil, err
		}
		if holder = admitted[key]; holder == nil {
			return nil, nil
		}
	}
	// The key may have left the object since it was listed.
	if nestedString(holder, "status", "publicKey") != key {
		return nil, nil
	}
	return holder, nil
}
