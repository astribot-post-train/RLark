package iam

import (
	"maps"
	"time"
)

// The login backoff locks a username and client address for 30 seconds after
// five failures. The table is capped so a flood of distinct keys cannot grow
// it without bound; once full, unknown keys are refused until entries expire.
const (
	maxFailureKeys  = 10000
	failuresPerLock = 5
	lockDuration    = 30 * time.Second
)

// failureState is a key's failed logins; it expires lockDuration after the last one.
type failureState struct {
	count int
	until time.Time
}

func (s *Server) limited(username, ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	state, exists := s.failures[username+"\x00"+ip]
	if exists && now.Before(state.until) {
		return state.count >= failuresPerLock
	}
	if len(s.failures) >= maxFailureKeys {
		maps.DeleteFunc(s.failures, func(_ string, state failureState) bool { return !now.Before(state.until) })
	}
	return len(s.failures) >= maxFailureKeys
}

func (s *Server) failed(username, ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, now := username+"\x00"+ip, time.Now()
	state := s.failures[key]
	if !now.Before(state.until) {
		state.count = 0
	}
	s.failures[key] = failureState{count: state.count + 1, until: now.Add(lockDuration)}
}

func (s *Server) clearFailure(username, ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failures, username+"\x00"+ip)
}
