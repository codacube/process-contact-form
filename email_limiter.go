package main

import (
	"strings"
	"sync"
	"time"
)

type emailRateLimiter struct {
	mu      sync.Mutex
	history map[string][]time.Time
	limit   int
	window  time.Duration
}

func newEmailRateLimiter(limit int, window time.Duration) *emailRateLimiter {
	limiter := &emailRateLimiter{
		history: make(map[string][]time.Time),
		limit:   limit,
		window:  window,
	}

	// Periodic cleanup every 15 minutes to prevent memory leaks
	go limiter.cleanupRoutine(15 * time.Minute)

	return limiter
}

func (l *emailRateLimiter) Allow(email string) bool {
	cleanEmail := strings.ToLower(strings.TrimSpace(email))

	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-l.window)

	// Filter out timestamps older than the 10-minute window
	validTimestamps := l.history[cleanEmail][:0]
	for _, t := range l.history[cleanEmail] {
		if t.After(cutoff) {
			validTimestamps = append(validTimestamps, t)
		}
	}

	if len(validTimestamps) >= l.limit {
		l.history[cleanEmail] = validTimestamps
		return false
	}

	// Record this submission
	l.history[cleanEmail] = append(validTimestamps, now)
	return true
}

func (l *emailRateLimiter) cleanupRoutine(interval time.Duration) {
	ticker := time.NewTicker(interval)
	for range ticker.C {
		l.mu.Lock()
		cutoff := time.Now().Add(-l.window)
		for email, timestamps := range l.history {
			valid := timestamps[:0]
			for _, t := range timestamps {
				if t.After(cutoff) {
					valid = append(valid, t)
				}
			}
			if len(valid) == 0 {
				delete(l.history, email)
			} else {
				l.history[email] = valid
			}
		}
		l.mu.Unlock()
	}
}
