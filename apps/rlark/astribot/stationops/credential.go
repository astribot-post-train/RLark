// Package stationops contains the Astribot station control gateway contract.
package stationops

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	credentialIssuer   = "astribot-iam/station-operations"
	credentialAudience = "astribot-station-operations"
	credentialLifetime = 30 * time.Second
)

type requestClaims struct {
	Method string `json:"method"`
	URI    string `json:"uri"`
	jwt.RegisteredClaims
}

// SignRequest gives a verified IAM account access to exactly one target HTTP
// method and URI. Use a key exclusively assigned to the station gateway.
func SignRequest(key ed25519.PrivateKey, subject, method, uri string, now time.Time) (string, error) {
	if len(key) != ed25519.PrivateKeySize || subject == "" || method == "" || !strings.HasPrefix(uri, "/api/v1/") {
		return "", errors.New("invalid station credential input")
	}
	now = now.UTC()
	claims := requestClaims{
		Method: method, URI: uri,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: credentialIssuer, Audience: jwt.ClaimStrings{credentialAudience}, Subject: subject,
			IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(credentialLifetime)),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(key)
}

func verifyRequest(key ed25519.PublicKey, raw, method, uri string, now time.Time) (string, error) {
	if len(key) != ed25519.PublicKeySize || len(raw) > 4096 {
		return "", errors.New("invalid station credential")
	}
	claims := new(requestClaims)
	token, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) {
		return key, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(credentialIssuer), jwt.WithAudience(credentialAudience),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil || !token.Valid || claims.Subject == "" || claims.IssuedAt == nil ||
		claims.ExpiresAt == nil || claims.ExpiresAt.Time.Sub(claims.IssuedAt.Time) != credentialLifetime ||
		claims.Method != method || claims.URI != uri {
		return "", errors.New("invalid station credential")
	}
	return claims.Subject, nil
}
