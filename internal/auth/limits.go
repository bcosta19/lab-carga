package auth

import (
	"container/list"
	"crypto/sha256"
	"strings"
	"sync"
	"time"
)

const (
	// Reject excess work instead of queueing requests behind SQLite or bcrypt.
	maxConcurrentPasswordOps = 4
	maxLoginAttempts         = 4096
	loginAttemptTTL          = 15 * time.Minute
)

func (s *Service) admitPasswordOp() bool {
	select {
	case s.passwordOps <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *Service) releasePasswordOp() { <-s.passwordOps }

// Fixed-size keys prevent attacker-controlled login strings from being retained.
type loginKey struct{ login, ip [sha256.Size]byte }

func makeLoginKey(login, ip string) loginKey {
	return loginKey{
		login: sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(login)))),
		ip:    sha256.Sum256([]byte(ip)),
	}
}

type loginAttempt struct {
	key      loginKey
	failures int
	nextTry  time.Time
	seen     time.Time
}

type loginAttempts struct {
	mu      sync.Mutex
	entries map[loginKey]*list.Element
	busy    map[loginKey]struct{}
	idle    list.List // attempts for failed logins in order of their last failure
}

func newLoginAttempts() loginAttempts {
	return loginAttempts{entries: make(map[loginKey]*list.Element), busy: make(map[loginKey]struct{})}
}

type loginOutcome uint8

const (
	loginAborted loginOutcome = iota
	loginFailed
	loginVerified
)

func (a *loginAttempts) begin(key loginKey, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for oldest := a.idle.Front(); oldest != nil && !now.Before(oldest.Value.(*loginAttempt).seen.Add(loginAttemptTTL)); oldest = a.idle.Front() {
		a.remove(oldest)
	}
	if _, ok := a.busy[key]; ok {
		return false
	}
	if e := a.entries[key]; e != nil {
		attempt := e.Value.(*loginAttempt)
		if !now.Before(attempt.seen.Add(loginAttemptTTL)) {
			a.remove(e)
		} else if now.Before(attempt.nextTry) {
			return false
		}
	}
	a.busy[key] = struct{}{}
	return true
}

func (a *loginAttempts) finish(key loginKey, now time.Time, outcome loginOutcome) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.busy, key)
	e := a.entries[key]
	if outcome != loginFailed {
		if outcome == loginVerified && e != nil {
			a.remove(e)
		}
		return
	}
	if e == nil {
		if len(a.entries) == maxLoginAttempts {
			a.remove(a.evictable(now))
		}
		e = a.idle.PushBack(&loginAttempt{key: key})
		a.entries[key] = e
	}
	attempt := e.Value.(*loginAttempt)
	attempt.seen = now
	attempt.failures = min(attempt.failures+1, 14)
	if attempt.failures >= 5 {
		attempt.nextTry = now.Add(min(time.Second<<(attempt.failures-5), 5*time.Minute))
	}
	a.idle.MoveToBack(e)
}

func (a *loginAttempts) remove(e *list.Element) {
	delete(a.entries, e.Value.(*loginAttempt).key)
	a.idle.Remove(e)
}

// evictable picks the oldest entry that is not locked out, so filling the table
// with cheap failures cannot reset an active backoff. If every entry is locked,
// the one whose lockout ends first goes.
func (a *loginAttempts) evictable(now time.Time) *list.Element {
	soonest := a.idle.Front()
	for e := soonest; e != nil; e = e.Next() {
		next := e.Value.(*loginAttempt).nextTry
		if !now.Before(next) {
			return e
		}
		if next.Before(soonest.Value.(*loginAttempt).nextTry) {
			soonest = e
		}
	}
	return soonest
}
