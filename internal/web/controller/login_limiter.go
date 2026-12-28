package controller

import (
	"strings"
	"sync"
	"time"
)

const (
	loginLimitMaxFailures = 5
	loginLimitWindow      = 5 * time.Minute
	loginLimitCooldown    = 15 * time.Minute
	// Hard ceiling on tracked (ip, username) records. The key includes the
	// caller-supplied username, so an unauthenticated attacker rotating
	// usernames would otherwise grow the map without bound.
	loginLimitMaxRecords = 10000
)

var defaultLoginLimiter = newLoginLimiter(loginLimitMaxFailures, loginLimitWindow, loginLimitCooldown)

type loginLimiter struct {
	mu          sync.Mutex
	now         func() time.Time
	maxFailures int
	window      time.Duration
	cooldown    time.Duration
	attempts    map[string]*loginLimitRecord
}

type loginLimitRecord struct {
	failures     []time.Time
	blockedUntil time.Time
}

func newLoginLimiter(maxFailures int, window, cooldown time.Duration) *loginLimiter {
	return &loginLimiter{
		now:         time.Now,
		maxFailures: maxFailures,
		window:      window,
		cooldown:    cooldown,
		attempts:    make(map[string]*loginLimitRecord),
	}
}

func (l *loginLimiter) allow(ip, username string) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	key := loginLimitKey(ip, username)
	record := l.attempts[key]
	if record == nil {
		return time.Time{}, true
	}
	now := l.now()
	if now.Before(record.blockedUntil) {
		return record.blockedUntil, false
	}
	record.blockedUntil = time.Time{}
	record.failures = pruneLoginFailures(record.failures, now.Add(-l.window))
	if len(record.failures) == 0 {
		delete(l.attempts, key)
	}
	return time.Time{}, true
}

func (l *loginLimiter) registerFailure(ip, username string) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	key := loginLimitKey(ip, username)
	record := l.attempts[key]
	if record == nil {
		l.evictForRoom(now)
		record = &loginLimitRecord{}
		l.attempts[key] = record
	}
	record.failures = pruneLoginFailures(record.failures, now.Add(-l.window))
	record.failures = append(record.failures, now)
	if len(record.failures) >= l.maxFailures {
		record.failures = nil
		record.blockedUntil = now.Add(l.cooldown)
		return record.blockedUntil, true
	}
	return time.Time{}, false
}

func (l *loginLimiter) registerSuccess(ip, username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, loginLimitKey(ip, username))
}

// evictForRoom keeps the attempts map bounded before inserting a new record.
// It first reclaims records that are no longer blocked and whose failures have
// aged out of the window; if the map is still at the ceiling (a genuine
// broad flood), it drops one arbitrary record so memory can never grow past the
// cap. Callers hold l.mu.
func (l *loginLimiter) evictForRoom(now time.Time) {
	if len(l.attempts) < loginLimitMaxRecords {
		return
	}
	cutoff := now.Add(-l.window)
	for key, record := range l.attempts {
		if now.Before(record.blockedUntil) {
			continue
		}
		record.failures = pruneLoginFailures(record.failures, cutoff)
		if len(record.failures) == 0 {
			delete(l.attempts, key)
		}
	}
	if len(l.attempts) < loginLimitMaxRecords {
		return
	}
	for key, record := range l.attempts {
		if now.Before(record.blockedUntil) {
			continue
		}
		delete(l.attempts, key)
		return
	}
	for key := range l.attempts {
		delete(l.attempts, key)
		return
	}
}

func loginLimitKey(ip, username string) string {
	return strings.TrimSpace(ip) + "\x00" + strings.ToLower(strings.TrimSpace(username))
}

func pruneLoginFailures(failures []time.Time, cutoff time.Time) []time.Time {
	keepFrom := 0
	for keepFrom < len(failures) && failures[keepFrom].Before(cutoff) {
		keepFrom++
	}
	return failures[keepFrom:]
}

// loginLimiterStatus is the read-only snapshot exposed to the panel
// (item 21): the configured policy plus every currently tracked
// (IP, username) pair, so the admin can see who is locked out and unblock.
type loginLimiterEntry struct {
	IP           string `json:"ip"`
	Username     string `json:"username"`
	Failures     int    `json:"failures"`
	Blocked      bool   `json:"blocked"`
	BlockedUntil int64  `json:"blockedUntil,omitempty"` // unix seconds
}

type loginLimiterStatus struct {
	MaxFailures int                 `json:"maxFailures"`
	WindowSecs  int64               `json:"windowSecs"`
	CooldownSec int64               `json:"cooldownSecs"`
	Entries     []loginLimiterEntry `json:"entries"`
}

func (l *loginLimiter) status() loginLimiterStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	st := loginLimiterStatus{
		MaxFailures: l.maxFailures,
		WindowSecs:  int64(l.window / time.Second),
		CooldownSec: int64(l.cooldown / time.Second),
		Entries:     []loginLimiterEntry{},
	}
	for key, record := range l.attempts {
		ip, username, _ := strings.Cut(key, "\x00")
		blocked := now.Before(record.blockedUntil)
		failures := len(pruneLoginFailures(record.failures, now.Add(-l.window)))
		if !blocked && failures == 0 {
			continue
		}
		entry := loginLimiterEntry{
			IP: ip, Username: username, Failures: failures, Blocked: blocked,
		}
		if blocked {
			entry.BlockedUntil = record.blockedUntil.Unix()
		}
		st.Entries = append(st.Entries, entry)
	}
	return st
}

// unblock clears the record for one (IP, username) pair; an empty username
// clears every record for the IP. Returns how many records were removed.
func (l *loginLimiter) unblock(ip, username string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if strings.TrimSpace(username) != "" {
		key := loginLimitKey(ip, username)
		if _, ok := l.attempts[key]; ok {
			delete(l.attempts, key)
			return 1
		}
		return 0
	}
	prefix := strings.TrimSpace(ip) + "\x00"
	removed := 0
	for key := range l.attempts {
		if strings.HasPrefix(key, prefix) {
			delete(l.attempts, key)
			removed++
		}
	}
	return removed
}
