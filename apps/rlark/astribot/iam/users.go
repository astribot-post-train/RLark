package iam

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	out := make([]User, 0, len(users))
	for _, u := range users {
		out = append(out, publicUser(u))
	}
	writeJSON(w, 200, map[string]any{"users": out, "stationOperatorEnabled": s.isStationOperator(roleRobotOperator)})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	a, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Role        Role   `json:"role"`
		Password    string `json:"password"`
		Disabled    bool   `json:"disabled"`
	}
	if utils.DecodeJSONBody(w, r, &req, maxRequestBytes) != nil {
		writeError(w, 400, "invalid request")
		return
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if !validUsername(req.Username) || req.DisplayName == "" || !s.assignableRole(req.Role) || !validPassword(req.Password) {
		writeError(w, 400, "invalid user data")
		return
	}
	id, err := newID("u_")
	if err != nil {
		writeError(w, 500, "internal error")
		return
	}
	u := User{ID: id, Username: req.Username, DisplayName: req.DisplayName, Role: req.Role, Disabled: req.Disabled, PasswordHash: hashPassword(req.Password)}
	if err = s.store.CreateUser(r.Context(), u); errors.Is(err, ErrConflict) {
		s.audit(r, a.user.Username, a.user.ID, "user-create", req.Username, "failure", nil)
		writeError(w, 409, "username already exists")
		return
	} else if err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	s.audit(r, a.user.Username, a.user.ID, "user-create", u.Username, "success", nil)
	u, err = s.store.GetUser(r.Context(), u.ID)
	if err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	writeJSON(w, 201, map[string]any{"user": publicUser(u)})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	a, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	target, ok := s.loadTarget(w, r)
	if !ok {
		return
	}
	if target.ID == a.user.ID {
		writeError(w, 400, "cannot delete the current user")
		return
	}
	if err := s.store.DeleteUser(r.Context(), target.ID); err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	s.audit(r, a.user.Username, a.user.ID, "user-delete", target.Username, "success", nil)
	w.WriteHeader(204)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	a, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	target, ok := s.loadTarget(w, r)
	if !ok {
		return
	}
	var req struct {
		DisplayName string `json:"displayName"`
		Role        Role   `json:"role"`
		Disabled    *bool  `json:"disabled"`
	}
	if utils.DecodeJSONBody(w, r, &req, maxRequestBytes) != nil {
		writeError(w, 400, "invalid request")
		return
	}
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.DisplayName == "" || !s.assignableRole(req.Role) {
		writeError(w, 400, "invalid user data")
		return
	}
	disabled := target.Disabled
	if req.Disabled != nil {
		disabled = *req.Disabled
	}
	if target.ID == a.user.ID && (disabled || req.Role != RoleAdmin) {
		writeError(w, 400, "cannot disable or demote the current admin")
		return
	}
	wasDisabled := target.Disabled
	target.DisplayName = req.DisplayName
	target.Role = req.Role
	target.Disabled = disabled
	if err := s.store.UpdateUser(r.Context(), target); err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	action := "user-update"
	if !wasDisabled && disabled {
		action = "user-disable"
	} else if wasDisabled && !disabled {
		action = "user-enable"
	}
	s.audit(r, a.user.Username, a.user.ID, action, target.Username, "success", nil)
	writeJSON(w, 200, map[string]any{"user": publicUser(target)})
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	a, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	target, ok := s.loadTarget(w, r)
	if !ok {
		return
	}
	var req struct {
		NewPassword string `json:"newPassword"`
	}
	if utils.DecodeJSONBody(w, r, &req, maxRequestBytes) != nil || !validPassword(req.NewPassword) {
		writeError(w, 400, "password must be at least 8 characters")
		return
	}
	if err := s.store.SetPassword(r.Context(), target.ID, hashPassword(req.NewPassword)); err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	s.audit(r, a.user.Username, a.user.ID, "password-reset", target.Username, "success", nil)
	w.WriteHeader(204)
}

// loadTarget reads the user the path names, or answers that it cannot.
func (s *Server) loadTarget(w http.ResponseWriter, r *http.Request) (User, bool) {
	target, err := s.store.GetUser(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		writeError(w, 404, "user not found")
	} else if err != nil {
		writeError(w, 503, "service unavailable")
	}
	return target, err == nil
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	limit := 100
	if n := r.URL.Query().Get("limit"); n != "" {
		parsed, err := strconv.Atoi(n)
		if err != nil || parsed < 1 || parsed > 500 {
			writeError(w, 400, "limit must be between 1 and 500")
			return
		}
		limit = parsed
	}
	events, err := s.store.ListAudit(r.Context(), r.URL.Query().Get("actor"), r.URL.Query().Get("action"), r.URL.Query().Get("result"), limit)
	if err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"events": events})
}

func validUsername(v string) bool {
	if len(v) < 3 || len(v) > 32 {
		return false
	}
	for i, c := range v {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && (c == '_' || c == '-')) {
			return false
		}
	}
	return true
}

func validPassword(value string) bool { return utf8.RuneCountInString(value) >= 8 && len(value) <= 72 }

// hashPassword takes a password validPassword accepted: bcrypt fails only on
// inputs over 72 bytes, and crypto/rand cannot fail.
func hashPassword(password string) string {
	hash, _ := bcrypt.GenerateFromPassword([]byte(password), 12)
	return string(hash)
}
