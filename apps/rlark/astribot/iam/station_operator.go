package iam

import (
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
	if key.Equal(s.submissionKey) {
		return errors.New("a separate valid station operator signing key is required")
	}
	s.stationKey = key
	return nil
}

func (s *Server) isStationOperator(role Role) bool {
	return role == roleRobotOperator && s.stationKey != nil
}

// RestrictStationOperator limits an enabled deployment to one IAM user ID.
// Configure it before the server accepts HTTP requests.
func (s *Server) RestrictStationOperator(userID string) {
	s.stationCanary = userID
}

func (s *Server) admitsStationOperator(user User) bool {
	return s.isStationOperator(user.Role) && (s.stationCanary == "" || user.ID == s.stationCanary)
}

func (s *Server) assignableRole(role Role) bool {
	return validRole(role) || s.isStationOperator(role)
}

func (s *Server) authorizeStationRequest(w http.ResponseWriter, r *http.Request, user User, method, uri string) {
	if !s.admitsStationOperator(user) || !authorization.AllowsAPI(string(user.Role), method, uri) {
		s.audit(r, user, "authorization", uri, auditDenied, map[string]any{"method": method})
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
