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

var errCredential = errors.New("invalid station credential")

type requestClaims struct {
	Method string `json:"method"`
	URI    string `json:"uri"`
	jwt.RegisteredClaims
}

// SignRequest gives a verified IAM account access to exactly one target HTTP
// method and URI. Use a key exclusively assigned to the station gateway.
func SignRequest(key ed25519.PrivateKey, subject, method, uri string, now time.Time) (string, error) {
	if !strings.HasPrefix(uri, "/api/v1/") {
		return "", errors.New("a station credential is only for an /api/v1/ address")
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
	if len(raw) > 4096 {
		return "", errCredential
	}
	claims := new(requestClaims)
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) {
		return key, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(credentialIssuer), jwt.WithAudience(credentialAudience),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil || claims.IssuedAt == nil {
		return "", errCredential
	}
	lifetime := claims.ExpiresAt.Sub(claims.IssuedAt.Time)
	if claims.Subject == "" || claims.Method != method || claims.URI != uri || lifetime != credentialLifetime {
		return "", errCredential
	}
	return claims.Subject, nil
}
