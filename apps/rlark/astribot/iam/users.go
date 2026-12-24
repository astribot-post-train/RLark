package iam

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	out := make([]User, 0, len(users))
	for _, u := range users {
		out = append(out, publicUser(u))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out, "stationOperatorEnabled": s.isStationOperator(roleRobotOperator)})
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
	if decodeJSON(w, r, &req) != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if !validUsername(req.Username) || req.DisplayName == "" || !s.assignableRole(req.Role) || !validPassword(req.Password) {
		writeError(w, http.StatusBadRequest, "invalid user data")
		return
	}
	u := User{
		ID: "u_" + randomHex(16), Username: req.Username, DisplayName: req.DisplayName,
		Role: req.Role, Disabled: req.Disabled, PasswordHash: hashPassword(req.Password),
	}
	err := s.store.CreateUser(r.Context(), u)
	if errors.Is(err, ErrConflict) {
		s.audit(r, a.user, "user-create", req.Username, auditFailure, nil)
		writeError(w, http.StatusConflict, "username already exists")
		return
	}
	if err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	s.audit(r, a.user, "user-create", u.Username, auditSuccess, nil)
	u, err = s.store.GetUser(r.Context(), u.ID)
	if err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": publicUser(u)})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	a, target, ok := s.adminTarget(w, r)
	if !ok {
		return
	}
	if target.ID == a.user.ID {
		writeError(w, http.StatusBadRequest, "cannot delete the current user")
		return
	}
	if err := s.store.DeleteUser(r.Context(), target.ID); err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	s.audit(r, a.user, "user-delete", target.Username, auditSuccess, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	a, target, ok := s.adminTarget(w, r)
	if !ok {
		return
	}
	var req struct {
		DisplayName string `json:"displayName"`
		Role        Role   `json:"role"`
		Disabled    *bool  `json:"disabled"`
	}
	if decodeJSON(w, r, &req) != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.DisplayName == "" || !s.assignableRole(req.Role) {
		writeError(w, http.StatusBadRequest, "invalid user data")
		return
	}
	wasDisabled, disabled := target.Disabled, target.Disabled
	if req.Disabled != nil {
		disabled = *req.Disabled
	}
	if target.ID == a.user.ID && (disabled || req.Role != RoleAdmin) {
		writeError(w, http.StatusBadRequest, "cannot disable or demote the current admin")
		return
	}
	target.DisplayName, target.Role, target.Disabled = req.DisplayName, req.Role, disabled
	if err := s.store.UpdateUser(r.Context(), target); err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	action := "user-update"
	if !wasDisabled && disabled {
		action = "user-disable"
	} else if wasDisabled && !disabled {
		action = "user-enable"
	}
	s.audit(r, a.user, action, target.Username, auditSuccess, nil)
	writeJSON(w, http.StatusOK, map[string]any{"user": publicUser(target)})
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	a, target, ok := s.adminTarget(w, r)
	if !ok {
		return
	}
	var req struct {
		NewPassword string `json:"newPassword"`
	}
	if decodeJSON(w, r, &req) != nil || !validPassword(req.NewPassword) {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	if err := s.store.SetPassword(r.Context(), target.ID, hashPassword(req.NewPassword)); err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	s.audit(r, a.user, "password-reset", target.Username, auditSuccess, nil)
	w.WriteHeader(http.StatusNoContent)
}

// adminTarget authenticates an administrator and reads the user the path names, or answers that it cannot.
func (s *Server) adminTarget(w http.ResponseWriter, r *http.Request) (authContext, User, bool) {
	a, ok := s.requireAdmin(w, r)
	if !ok {
		return a, User{}, false
	}
	target, err := s.store.GetUser(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "user not found")
	} else if err != nil {
		refuse(w, http.StatusServiceUnavailable)
	}
	return a, target, err == nil
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	query, limit := r.URL.Query(), 100
	if n := query.Get("limit"); n != "" {
		parsed, err := strconv.Atoi(n)
		if err != nil || parsed < 1 || parsed > 500 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 500")
			return
		}
		limit = parsed
	}
	events, err := s.store.ListAudit(r.Context(), query.Get("actor"), query.Get("action"), query.Get("result"), limit)
	if err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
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
