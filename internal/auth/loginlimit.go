package auth

import (
	"sync"
	"time"
)

// LoginLimiter throttles admin password attempts by source address. It is a
// shared, server-wide counter (not a per-request sleep): a wrong password
// opens an exponentially growing backoff for that address, and enough
// failures inside one window lock it out for a fixed stretch. Parallel
// requests from the same address therefore cannot amplify guesses — the
// second and later attempts inside the window are refused before bcrypt
// runs at all.
//
// Keyed by remote address only. Forwarded-for headers are deliberately not
// consulted: behind the fleet gateway every request shares the gateway's
// address, and a spoofable header would let an attacker rotate keys past
// the limiter.
type LoginLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]*loginEntry

	maxFailures int           // failures that trigger the hard lockout
	lockout     time.Duration // how long a locked-out address waits
	baseDelay   time.Duration // first-failure backoff
	maxDelay    time.Duration // backoff ceiling
	forgetAfter time.Duration // idle time before an entry is pruned
}

type loginEntry struct {
	failures     int
	blockedUntil time.Time
	last         time.Time
}

// NewLoginLimiter builds the default limiter: one free mistype, then 500ms
// doubling to 30s, and a 10-minute lockout after 10 consecutive failures.
func NewLoginLimiter() *LoginLimiter {
	return &LoginLimiter{
		now:         time.Now,
		entries:     make(map[string]*loginEntry),
		maxFailures: 10,
		lockout:     10 * time.Minute,
		baseDelay:   500 * time.Millisecond,
		maxDelay:    30 * time.Second,
		forgetAfter: time.Hour,
	}
}

// Allow reports whether addr may attempt a password check now, and when it
// may try again if not.
func (l *LoginLimiter) Allow(addr string) (time.Duration, bool) {
	if l == nil {
		return 0, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[addr]
	if e == nil {
		return 0, true
	}
	now := l.now()
	if now.Before(e.blockedUntil) {
		return e.blockedUntil.Sub(now), false
	}
	return 0, true
}

// Fail records one wrong password for addr and returns the backoff it just
// opened. The caller answers 401; the delay is enforced by the next Allow,
// never by sleeping in the request goroutine.
func (l *LoginLimiter) Fail(addr string) time.Duration {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.pruneLocked(now)
	e := l.entries[addr]
	if e == nil {
		e = &loginEntry{}
		l.entries[addr] = e
	}
	e.failures++
	e.last = now
	var delay time.Duration
	switch {
	case e.failures >= l.maxFailures:
		delay = l.lockout
	case e.failures < 2:
		// One free attempt: mistyping once (then correcting it, or fixing
		// the new-password field) must not lock the operator out.
		delay = 0
	default:
		delay = l.baseDelay << (e.failures - 2)
		if delay > l.maxDelay || delay <= 0 {
			delay = l.maxDelay
		}
	}
	e.blockedUntil = now.Add(delay)
	return delay
}

// Reset clears addr's history after a successful authentication.
func (l *LoginLimiter) Reset(addr string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.entries, addr)
	l.mu.Unlock()
}

// pruneLocked drops long-idle entries so the map cannot grow without bound
// (one entry per source address ever seen). Callers hold the lock.
func (l *LoginLimiter) pruneLocked(now time.Time) {
	if len(l.entries) < 1024 {
		return
	}
	for addr, e := range l.entries {
		if now.Sub(e.last) > l.forgetAfter && !now.Before(e.blockedUntil) {
			delete(l.entries, addr)
		}
	}
}
