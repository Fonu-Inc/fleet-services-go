package httpx

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const bucketSweepEvery = time.Minute

type tokenBucket struct {
	tokens    float64
	maxTokens float64
	refillRPS float64
	lastRefil time.Time
	mu        sync.Mutex
}

func (b *tokenBucket) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	elapsed := now.Sub(b.lastRefil).Seconds()
	b.tokens = min(b.maxTokens, b.tokens+elapsed*b.refillRPS)
	b.lastRefil = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type rateLimiter struct {
	mu        sync.Mutex
	buckets   map[string]*tokenBucket
	rps       float64
	burst     float64
	idleAfter time.Duration
	swept     time.Time
}

func newRateLimiter(rps, burst int) *rateLimiter {
	return &rateLimiter{
		buckets:   make(map[string]*tokenBucket),
		rps:       float64(rps),
		burst:     float64(burst),
		idleAfter: max(bucketSweepEvery, time.Duration(float64(burst)/float64(rps)*float64(time.Second))),
		swept:     time.Now(),
	}
}

func (rl *rateLimiter) bucket(ip string) *tokenBucket {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.sweep()
	b, ok := rl.buckets[ip]
	if !ok {
		b = &tokenBucket{
			tokens:    rl.burst,
			maxTokens: rl.burst,
			refillRPS: rl.rps,
			lastRefil: time.Now(),
		}
		rl.buckets[ip] = b
	}
	return b
}

// A bucket idle long enough to have refilled is the same as a new one, so it can go.
func (rl *rateLimiter) sweep() {
	now := time.Now()
	if now.Sub(rl.swept) < bucketSweepEvery {
		return
	}
	rl.swept = now
	for ip, b := range rl.buckets {
		b.mu.Lock()
		idle := now.Sub(b.lastRefil) > rl.idleAfter
		b.mu.Unlock()
		if idle {
			delete(rl.buckets, ip)
		}
	}
}

// GPS ingest is exempt: device traffic arrives through a few gateway IPs.
func WithRateLimit(next http.Handler, rps, burst int) http.Handler {
	if rps <= 0 {
		return next
	}
	rl := newRateLimiter(rps, burst)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isGPSIngestPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		ip := clientIP(r)
		if !rl.bucket(ip).allow() {
			w.Header().Set("Retry-After", "1")
			WriteError(w, http.StatusTooManyRequests, "rate limit exceeded")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isGPSIngestPath(path string) bool {
	return strings.HasPrefix(path, "/tracking/ingest")
}

// Only an in-cluster peer (Kong) is trusted to report the caller, and Kong appends the
// address it resolved last, so earlier X-Forwarded-For entries are caller-supplied.
func clientIP(r *http.Request) string {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	if ip := net.ParseIP(peer); ip == nil || (!ip.IsPrivate() && !ip.IsLoopback()) {
		return peer
	}
	forwarded := r.Header.Values("X-Forwarded-For")
	if len(forwarded) == 0 {
		return peer
	}
	hops := strings.Split(forwarded[len(forwarded)-1], ",")
	if last := strings.TrimSpace(hops[len(hops)-1]); last != "" {
		return last
	}
	return peer
}
