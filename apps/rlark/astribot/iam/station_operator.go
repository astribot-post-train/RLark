package iam

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"net/http"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/authorization"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationops"
)

const roleRobotOperator Role = authorization.RobotOperatorRole

// ConfigureStationOperator enables role admission with a dedicated signing
// key. Configure the service before constructing its HTTP handler.
func (s *Server) ConfigureStationOperator(key ed25519.PrivateKey) error {
	if len(key) != ed25519.PrivateKeySize ||
		!bytes.Equal(key, ed25519.NewKeyFromSeed(key[:ed25519.SeedSize])) ||
		bytes.Equal(key, s.submissionKey) {
		return errors.New("a separate valid station operator signing key is required")
	}
	s.stationKey = append(ed25519.PrivateKey(nil), key...)
	return nil
}

func (s *Server) isStationOperator(role Role) bool {
	return role == roleRobotOperator && len(s.stationKey) == ed25519.PrivateKeySize
}

func (s *Server) assignableRole(role Role) bool {
	return validRole(role) || s.isStationOperator(role)
}

func (s *Server) authorizeStationRequest(w http.ResponseWriter, r *http.Request, user User, method, uri string) {
	if !s.isStationOperator(user.Role) || !authorization.AllowsAPI(string(user.Role), method, uri) {
		s.audit(r, user.Username, user.ID, "authorization", uri, "denied", map[string]any{"method": method})
		w.WriteHeader(http.StatusForbidden)
		return
	}
	token, err := stationops.SignRequest(s.stationKey, user.ID, method, uri, time.Now())
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("X-IAM-Route", "station-operator")
	w.Header().Set("X-IAM-Upstream", token)
	w.WriteHeader(http.StatusOK)
}
