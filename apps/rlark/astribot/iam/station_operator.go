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

// RestrictStationOperator limits an enabled deployment to one IAM user ID.
// Configure it before the server accepts HTTP requests.
func (s *Server) RestrictStationOperator(userID string) {
	s.stationCanary = userID
}

func (s *Server) admitsStationOperator(user User) bool {
	return user.Role == roleRobotOperator && s.stationKey != nil && (s.stationCanary == "" || user.ID == s.stationCanary)
}

// assignableRole says whether an account may be given the role: the station operator's only where it is enabled.
func (s *Server) assignableRole(role Role) bool {
	switch role {
	case RoleAdmin, RoleOperator, RoleViewer:
		return true
	}
	return role == roleRobotOperator && s.stationKey != nil
}

// authorizeStationCall judges a station operator's call and has nginx send it to the station gateway.
func (s *Server) authorizeStationCall(header http.Header, asked askedRequest) *denial {
	if !s.admitsStationOperator(asked.user) || !authorization.AllowsAPI(string(asked.user.Role), asked.method, asked.uri) {
		return &denial{http.StatusForbidden, auditDenied, map[string]any{"method": asked.method}}
	}
	token, err := stationops.SignRequest(s.stationKey, asked.user.ID, asked.method, asked.uri, time.Now())
	if err != nil {
		return &denial{status: http.StatusServiceUnavailable}
	}
	header.Set("X-IAM-Route", "station-operator")
	header.Set("X-IAM-Upstream", token)
	return nil
}
