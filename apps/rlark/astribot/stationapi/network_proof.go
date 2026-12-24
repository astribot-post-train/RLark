package stationapi

import (
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/keyindex"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"k8s.io/client-go/dynamic"
)

// NodeKeys tells which node asks by its WireGuard key: a request proves its key here (network_proof.go), and the key's
// enrollment or admission is looked up (network_holder.go).
type NodeKeys struct {
	Client   dynamic.Interface
	Enrolled *keyindex.Index
	Admitted *keyindex.Index
	Now      func() time.Time

	// secret is what the server's key of each challenge is derived from.
	secret [32]byte
}

func NewNodeKeys(client dynamic.Interface, enrolled *keyindex.Index) *NodeKeys {
	k := &NodeKeys{Client: client, Enrolled: enrolled, Admitted: keyindex.Admitted(client), Now: time.Now}
	_, _ = rand.Read(k.secret[:]) // crypto/rand does not fail
	return k
}

const documentChallengeLife = time.Minute

// serverKey is the server's key for one challenge of one node. It is derived again when the proof arrives, so nothing is
// stored for a challenge.
func (k *NodeKeys) serverKey(challenge, publicKey []byte) *ecdh.PrivateKey {
	// Neither call fails for these lengths.
	info := "rlark station network document challenge" + string(challenge) + string(publicKey)
	seed, _ := hkdf.Key(sha256.New, k.secret[:], nil, info, 32)
	key, _ := ecdh.X25519().NewPrivateKey(seed)
	return key
}

// proven says whether the request proves its public key; if not, it has answered the request, with a challenge. Any key
// is given one, so the answer does not say which keys are nodes.
func (k *NodeKeys) proven(w http.ResponseWriter, r *http.Request, request nodeapi.KeyProof) bool {
	publicKey, valid := stationidentity.WireguardKey(request.PublicKey)
	if !valid {
		writeError(w, r, http.StatusBadRequest, "public_key must be a WireGuard public key")
		return false
	}
	now := k.Now()
	challenge, _ := base64.StdEncoding.DecodeString(request.Challenge)
	proof, _ := base64.StdEncoding.DecodeString(request.Proof)
	if k.proves(publicKey, challenge, proof, now) {
		return true
	}
	// Also the answer to a proof that is wrong, too old or for the challenge of another process: the node starts over
	// with this one.
	challenge = binary.BigEndian.AppendUint64(nil, uint64(now.Unix()))
	challenge = append(challenge, make([]byte, 16)...)
	_, _ = rand.Read(challenge[8:])
	httpjson.Write(w, http.StatusUnauthorized, nodeapi.Challenge{
		Challenge: base64.StdEncoding.EncodeToString(challenge),
		ServerKey: base64.StdEncoding.EncodeToString(k.serverKey(challenge, publicKey).PublicKey().Bytes()),
	})
	return false
}

// proves says whether proof is the one the holder of the key's private half makes for a challenge that is still good.
func (k *NodeKeys) proves(publicKey, challenge, proof []byte, now time.Time) bool {
	if len(challenge) != 24 || now.Sub(time.Unix(int64(binary.BigEndian.Uint64(challenge)), 0)) > documentChallengeLife {
		return false
	}
	node, _ := ecdh.X25519().NewPublicKey(publicKey)
	shared, err := k.serverKey(challenge, publicKey).ECDH(node)
	if err != nil {
		// A key of low order has no secret with anyone: it proves nothing.
		return false
	}
	return hmac.Equal(nodeapi.Prove(shared, challenge), proof)
}
