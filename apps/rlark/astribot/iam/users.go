package iam

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
)

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.requireAdmin(r); err != nil {
		return err
	}
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		return err
	}
	out := make([]User, 0, len(users))
	for _, u := range users {
		out = append(out, publicUser(u))
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"users": out, "stationOperatorEnabled": s.isStationOperator(roleRobotOperator)})
	return nil
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) error {
	a, err := s.requireAdmin(r)
	if err != nil {
		return err
	}
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Role        Role   `json:"role"`
		Password    string `json:"password"`
		Disabled    bool   `json:"disabled"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if !validUsername(req.Username) || req.DisplayName == "" || !s.assignableRole(req.Role) || !validPassword(req.Password) {
		return errInvalidUser
	}
	u := User{
		ID: "u_" + randomHex(16), Username: req.Username, DisplayName: req.DisplayName,
		Role: req.Role, Disabled: req.Disabled, PasswordHash: hashPassword(req.Password),
	}
	err = s.store.CreateUser(r.Context(), u)
	if errors.Is(err, ErrConflict) {
		s.audit(r, a.user, "user-create", req.Username, auditFailure, nil)
		return &refusal{http.StatusConflict, "username already exists"}
	}
	if err != nil {
		return err
	}
	s.audit(r, a.user, "user-create", u.Username, auditSuccess, nil)
	u, err = s.store.GetUser(r.Context(), u.ID)
	if err != nil {
		return err
	}
	httpjson.Write(w, http.StatusCreated, map[string]any{"user": publicUser(u)})
	return nil
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) error {
	a, target, err := s.adminTarget(r)
	if err != nil {
		return err
	}
	if target.ID == a.user.ID {
		return &refusal{http.StatusBadRequest, "cannot delete the current user"}
	}
	if err := s.store.DeleteUser(r.Context(), target.ID); err != nil {
		return err
	}
	s.audit(r, a.user, "user-delete", target.Username, auditSuccess, nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) error {
	a, target, err := s.adminTarget(r)
	if err != nil {
		return err
	}
	var req struct {
		DisplayName string `json:"displayName"`
		Role        Role   `json:"role"`
		Disabled    *bool  `json:"disabled"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.DisplayName == "" || !s.assignableRole(req.Role) {
		return errInvalidUser
	}
	wasDisabled, disabled := target.Disabled, target.Disabled
	if req.Disabled != nil {
		disabled = *req.Disabled
	}
	if target.ID == a.user.ID && (disabled || req.Role != RoleAdmin) {
		return &refusal{http.StatusBadRequest, "cannot disable or demote the current admin"}
	}
	target.DisplayName, target.Role, target.Disabled = req.DisplayName, req.Role, disabled
	if err := s.store.UpdateUser(r.Context(), target); err != nil {
		return err
	}
	action := "user-update"
	if !wasDisabled && disabled {
		action = "user-disable"
	} else if wasDisabled && !disabled {
		action = "user-enable"
	}
	s.audit(r, a.user, action, target.Username, auditSuccess, nil)
	httpjson.Write(w, http.StatusOK, map[string]any{"user": publicUser(target)})
	return nil
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) error {
	a, target, err := s.adminTarget(r)
	if err != nil {
		return err
	}
	var req struct {
		NewPassword string `json:"newPassword"`
	}
	if decodeJSON(w, r, &req) != nil || !validPassword(req.NewPassword) {
		return errShortPassword
	}
	if err := s.store.SetPassword(r.Context(), target.ID, hashPassword(req.NewPassword)); err != nil {
		return err
	}
	s.audit(r, a.user, "password-reset", target.Username, auditSuccess, nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// adminTarget authenticates an administrator and reads the user the path names.
func (s *Server) adminTarget(r *http.Request) (authContext, User, error) {
	a, err := s.requireAdmin(r)
	if err != nil {
		return a, User{}, err
	}
	target, err := s.store.GetUser(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		err = &refusal{http.StatusNotFound, "user not found"}
	}
	return a, target, err
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.requireAdmin(r); err != nil {
		return err
	}
	query, limit := r.URL.Query(), 100
	if n := query.Get("limit"); n != "" {
		parsed, err := strconv.Atoi(n)
		if err != nil || parsed < 1 || parsed > 500 {
			return &refusal{http.StatusBadRequest, "limit must be between 1 and 500"}
		}
		limit = parsed
	}
	events, err := s.store.ListAudit(r.Context(), query.Get("actor"), query.Get("action"), query.Get("result"), limit)
	if err != nil {
		return err
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"events": events})
	return nil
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
