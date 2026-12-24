package middleware

import (
	"container/list"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/your-org/go-web-base/internal/platform/ctxutil"
	"github.com/your-org/go-web-base/internal/platform/security"
)

// ResolveClientIP only honours forwarding headers when the direct peer is a
// trusted proxy. It walks X-Forwarded-For from right to left, skipping trusted
// proxy hops, so a spoofed left-most entry cannot win.
func ResolveClientIP(remoteAddr, xff, xRealIP string, isTrusted func(net.IP) bool) string {
	direct := ""
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		direct = host
	} else {
		direct = strings.TrimSpace(remoteAddr)
	}
	ip := net.ParseIP(direct)
	if ip == nil || !isTrusted(ip) {
		return direct
	}

	if xff != "" {
		parts := strings.Split(xff, ",")
		// Right-to-left: the first untrusted hop is the real client.
		for i := len(parts) - 1; i >= 0; i-- {
			candidate := net.ParseIP(strings.TrimSpace(parts[i]))
			if candidate == nil {
				continue
			}
			if !isTrusted(candidate) {
				return candidate.String()
			}
		}
	}
	// No untrusted hop in XFF: prefer X-Real-IP, then the oldest trusted hop.
	if candidate := net.ParseIP(strings.TrimSpace(xRealIP)); candidate != nil {
		return candidate.String()
	}
	for _, part := range strings.Split(xff, ",") {
		if candidate := net.ParseIP(strings.TrimSpace(part)); candidate != nil {
			return candidate.String()
		}
	}
	return direct
}

// directPeerIP returns the IP of the socket peer, ignoring all forwarding
// headers. Trust decisions about proxies must be based on this value, never
// on a header-derived client IP.
func directPeerIP(remoteAddr string) net.IP {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	return net.ParseIP(host)
}

// ClientIP installs the resolved peer address in the request context.
func ClientIP(isTrusted func(net.IP) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := ResolveClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"),
				r.Header.Get("X-Real-Ip"), isTrusted)
			next.ServeHTTP(w, r.WithContext(ctxutil.WithClientIP(r.Context(), ip)))
		})
	}
}

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// RequestID generates a cryptographic id by default. An external id is only
// accepted from a trusted proxy and only when it passes strict validation.
func RequestID(log *slog.Logger, isTrusted func(net.IP) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, err := security.RandomToken(16)
			if err != nil {
				// Never ignore rand.Read failures; log and use a non-security
				// fallback id that is still unique enough for log correlation.
				log.Error("request id randomness failed", "error", err)
				id = "fallback-" + strconv.FormatInt(time.Now().UnixNano(), 36)
			}
			// Trust must be decided on the DIRECT socket peer, not on the
			// header-derived client IP: a spoofed X-Forwarded-For could
			// otherwise make an untrusted caller look like a trusted proxy.
			peer := directPeerIP(r.RemoteAddr)
			external := strings.TrimSpace(r.Header.Get("X-Request-ID"))
			if peer != nil && isTrusted(peer) && requestIDPattern.MatchString(external) {
				id = external
			}
			w.Header().Set("X-Request-ID", id)
			next.ServeHTTP(w, r.WithContext(ctxutil.WithRequestID(r.Context(), id)))
		})
	}
}

type limiterEntry struct {
	key    string
	seen   time.Time
	elem   *list.Element
	bucket *rate.Limiter // per-key token bucket
}

// BoundedLimiter is a token-bucket limiter with a hard cap on tracked keys.
// Every key (client IP, or IP+username for login) owns its OWN token bucket,
// so one noisy source cannot consume another source's allowance. A separate
// global bucket provides an aggregate ceiling as a backstop.
//
// Stale keys are purged and the least-recently-used key is evicted when the
// cap is reached, so random source IPs cannot exhaust memory.
type BoundedLimiter struct {
	mu      sync.Mutex
	global  *rate.Limiter
	rps     float64
	burst   int
	maxKeys int
	idleFor time.Duration
	entries map[string]*limiterEntry
	order   *list.List
}

// globalFactor keeps the aggregate ceiling well above normal per-key traffic
// so a handful of busy clients cannot exhaust the shared bucket and starve
// others. It only trips under a broad flood of many distinct keys.
const globalFactor = 64

// NewBoundedLimiter creates a limiter with bounded per-key storage.
func NewBoundedLimiter(rps float64, burst, maxKeys int) *BoundedLimiter {
	if maxKeys <= 0 {
		maxKeys = 4096
	}
	return &BoundedLimiter{
		global:  rate.NewLimiter(rate.Limit(rps*globalFactor), burst*globalFactor),
		rps:     rps,
		burst:   burst,
		maxKeys: maxKeys,
		idleFor: 10 * time.Minute,
		entries: make(map[string]*limiterEntry, maxKeys),
		order:   list.New(),
	}
}

// Allow reports whether one event for key is permitted. The key's own bucket
// is checked first: a rejected key must not drain the global backstop, or a
// single noisy source could starve every other client.
func (l *BoundedLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()

	e, ok := l.entries[key]
	if !ok {
		l.purgeStale(now)
		for len(l.entries) >= l.maxKeys {
			back := l.order.Back()
			if back == nil {
				break
			}
			delete(l.entries, back.Value.(string))
			l.order.Remove(back)
		}
		e = &limiterEntry{
			key:    key,
			elem:   l.order.PushFront(key),
			bucket: rate.NewLimiter(rate.Limit(l.rps), l.burst),
		}
		l.entries[key] = e
	}
	e.seen = now
	l.order.MoveToFront(e.elem)

	if !e.bucket.Allow() {
		return false
	}
	return l.global.Allow()
}

// Len reports the current number of tracked keys (used by tests).
func (l *BoundedLimiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

func (l *BoundedLimiter) purgeStale(now time.Time) {
	// order is sorted by seen (most recent first), so the tail is the oldest.
	// Once an entry is still fresh, every entry ahead of it is fresher too.
	for e := l.order.Back(); e != nil; {
		prev := e.Prev()
		entry := l.entries[e.Value.(string)]
		if entry == nil {
			e = prev
			continue
		}
		if now.Sub(entry.seen) <= l.idleFor {
			break
		}
		delete(l.entries, entry.key)
		l.order.Remove(e)
		e = prev
	}
}

// RateLimit rejects excess requests with 429. Health and static routes are
// mounted outside this middleware by the router.
func RateLimit(l *BoundedLimiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := ctxutil.ClientIP(r.Context())
			if key == "" {
				key = "unknown"
			}
			if !l.Allow(key) {
				w.Header().Set("Retry-After", "1")
				http.Error(w, "请求过于频繁，请稍后再试", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CrossOrigin installs the standard-library cross-origin protection.
func CrossOrigin(cop *http.CrossOriginProtection) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler { return cop.Handler(next) }
}
