package camerarelay

import "sync"

// Limiter bounds the live camera streams relayed at once, in all and per user: each stream holds a member API server
// proxy connection for as long as someone watches.
type Limiter struct {
	mu      sync.Mutex
	total   int
	perUser map[string]int
}

// Acquire takes a stream for the user; a limit of 0 is none.
func (l *Limiter) Acquire(user string, globalLimit, userLimit int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.perUser == nil {
		l.perUser = make(map[string]int)
	}
	if globalLimit > 0 && l.total >= globalLimit || userLimit > 0 && l.perUser[user] >= userLimit {
		return false
	}
	l.total++
	l.perUser[user]++
	return true
}

func (l *Limiter) Release(user string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	l.perUser[user]--
	if l.perUser[user] == 0 {
		delete(l.perUser, user)
	}
}
