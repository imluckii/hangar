package auth

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// SessionStore holds ephemeral admin sessions (single admin, single node):
// random tokens minted by POST /api/admin/login, dropped on restart.
// Re-login after a restart is acceptable for the panel.
type SessionStore struct {
	mu       sync.Mutex
	sessions map[string]time.Time // token -> expires
	ttl      time.Duration
	now      func() time.Time
}

// NewSessionStore builds a session store with the given TTL (default 24h).
func NewSessionStore(ttl time.Duration) *SessionStore {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &SessionStore{
		sessions: make(map[string]time.Time),
		ttl:      ttl,
		now:      time.Now,
	}
}

// Create mints a new admin session and returns its token.
func (s *SessionStore) Create() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf[:])
	s.mu.Lock()
	s.sessions[token] = s.now().Add(s.ttl)
	s.sweepLocked()
	s.mu.Unlock()
	return token, nil
}

// Valid reports whether the token is a live session.
func (s *SessionStore) Valid(token string) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked()
	exp, ok := s.sessions[token]
	return ok && s.now().Before(exp)
}

// Revoke drops one session (logout).
func (s *SessionStore) Revoke(token string) {
	s.mu.Lock()
	delete(s.sessions, token)
	s.mu.Unlock()
}

// RevokeAllExcept drops every session but keep (password changes: existing
// browsers stay signed in, everything else must log in again). An empty
// keep drops all sessions.
func (s *SessionStore) RevokeAllExcept(keep string) {
	s.mu.Lock()
	for token := range s.sessions {
		if token != keep {
			delete(s.sessions, token)
		}
	}
	s.mu.Unlock()
}

// sweepLocked drops expired sessions; callers hold the lock.
func (s *SessionStore) sweepLocked() {
	now := s.now()
	for token, exp := range s.sessions {
		if now.After(exp) {
			delete(s.sessions, token)
		}
	}
}
