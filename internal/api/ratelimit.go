package api

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type rateBucket struct {
	count   int
	resetAt time.Time
}

// ipRateLimiter limita falhas repetidas por IP em janela fixa, evitando brute-force e CPU DoS (PBKDF2).
type ipRateLimiter struct {
	limit         int
	window        time.Duration
	maxTrackedIPs int

	mu      sync.Mutex
	buckets map[string]rateBucket
}

func newIPRateLimiter(limit int, window time.Duration, maxTrackedIPs int) *ipRateLimiter {
	if maxTrackedIPs <= 0 {
		maxTrackedIPs = 2048
	}
	return &ipRateLimiter{
		limit:         limit,
		window:        window,
		maxTrackedIPs: maxTrackedIPs,
		buckets:       make(map[string]rateBucket),
	}
}

func (l *ipRateLimiter) IsBlocked(ip string) (bool, time.Duration) {
	if l == nil || ip == "" {
		return false, 0
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[ip]
	if !ok {
		return false, 0
	}
	if !now.Before(b.resetAt) {
		delete(l.buckets, ip)
		return false, 0
	}
	if b.count >= l.limit {
		return true, time.Until(b.resetAt)
	}
	return false, 0
}

func (l *ipRateLimiter) RecordFailure(ip string) {
	if l == nil || ip == "" {
		return
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.buckets) >= l.maxTrackedIPs {
		for k, b := range l.buckets {
			if !now.Before(b.resetAt) {
				delete(l.buckets, k)
			}
		}
		if len(l.buckets) >= l.maxTrackedIPs {
			for k := range l.buckets {
				delete(l.buckets, k)
				break
			}
		}
	}

	b, ok := l.buckets[ip]
	if !ok || !now.Before(b.resetAt) {
		l.buckets[ip] = rateBucket{count: 1, resetAt: now.Add(l.window)}
		return
	}
	b.count++
	l.buckets[ip] = b
}

func (l *ipRateLimiter) Reset(ip string) {
	if l == nil || ip == "" {
		return
	}
	l.mu.Lock()
	delete(l.buckets, ip)
	l.mu.Unlock()
}

func clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	addr := strings.TrimSpace(r.RemoteAddr)
	if addr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return strings.TrimSpace(host)
	}
	return addr
}
