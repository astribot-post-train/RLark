package iam

import "time"

// The login backoff locks a username and client address for 30 seconds after
// five failures. The table is capped so a flood of distinct keys cannot grow
// it without bound; once full, unknown keys are refused until entries expire.
const (
	maxFailureKeys  = 10000
	failuresPerLock = 5
	lockDuration    = 30 * time.Second
)

type failureState struct {
	count int
	until time.Time
}

func (s *Server) limited(username, ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := username + "\x00" + ip
	state, exists := s.failures[key]
	if !exists && len(s.failures) >= maxFailureKeys {
		return true
	}
	if time.Now().Before(state.until) {
		return true
	}
	if !state.until.IsZero() {
		delete(s.failures, key)
	}
	return false
}

func (s *Server) failed(username, ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := username + "\x00" + ip
	if _, exists := s.failures[key]; !exists && len(s.failures) >= maxFailureKeys {
		now := time.Now()
		for key, state := range s.failures {
			if !state.until.IsZero() && !now.Before(state.until) {
				delete(s.failures, key)
			}
		}
		if len(s.failures) >= maxFailureKeys {
			return
		}
	}
	state := s.failures[key]
	state.count++
	if state.count >= failuresPerLock {
		state.count = 0
		state.until = time.Now().Add(lockDuration)
	}
	s.failures[key] = state
}

func (s *Server) clearFailure(username, ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failures, username+"\x00"+ip)
}
