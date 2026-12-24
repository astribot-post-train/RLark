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

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

const documentChallengeLife = time.Minute

// documentRequest is what a node asks for its WireGuard key: the key alone, and then again with the challenge it was
// answered and its proof, an HMAC over the challenge under the X25519 secret of its private key and the server's key.
type documentRequest struct {
	PublicKey string `json:"public_key"`
	Challenge string `json:"challenge,omitempty"`
	Proof     string `json:"proof,omitempty"`
}

// serverKey is the server's key for one challenge of one node. It is derived again when the proof arrives, so nothing is
// stored for a challenge.
func (d *NetworkDocuments) serverKey(challenge, publicKey []byte) *ecdh.PrivateKey {
	// Neither call fails for these lengths.
	seed, _ := hkdf.Key(sha256.New, d.secret[:], nil, "rlark station network document challenge"+string(challenge)+string(publicKey), 32)
	key, _ := ecdh.X25519().NewPrivateKey(seed)
	return key
}

// proven says whether the request proves its public key; if not, it has answered the request, with a challenge. Any key
// is given one, so the answer does not say which keys are nodes.
func (d *NetworkDocuments) proven(w http.ResponseWriter, r *http.Request, request documentRequest) bool {
	publicKey, valid := stationidentity.WireguardKey(request.PublicKey)
	if !valid {
		writeError(w, r, http.StatusBadRequest, "public_key must be a WireGuard public key")
		return false
	}
	now := d.Now()
	challenge, _ := base64.StdEncoding.DecodeString(request.Challenge)
	proof, _ := base64.StdEncoding.DecodeString(request.Proof)
	if d.proves(publicKey, challenge, proof, now) {
		return true
	}
	// Also the answer to a proof that is wrong, too old or for the challenge of another process: the node starts over
	// with this one.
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
