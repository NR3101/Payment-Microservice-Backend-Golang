package gateway

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/NR3101/payments/internal/platform/authn"
	"github.com/NR3101/payments/internal/platform/httpx"
	"github.com/redis/go-redis/v9"
)

//go:embed ratelimit.lua
var tokenBucketLua string // tokenBucketLua is a Lua script that implements a token bucket rate limiter.

var tokenBucket = redis.NewScript(tokenBucketLua)

// Limiter is a rate limiter that uses Redis to store the state of the token bucket. It is used to limit the number of requests per minute for a given key (IP address or user ID).
type Limiter struct {
	rdb    *redis.Client
	limit  int
	period time.Duration
}

func NewLimiter(rdb *redis.Client, limit int, period time.Duration) *Limiter {
	return &Limiter{rdb: rdb, limit: limit, period: period}
}

// Decision is the result of a rate limit check. It indicates whether the request is allowed, how many requests are remaining, and how long to wait before retrying.
type Decision struct {
	Allowed    bool
	Remaining  int
	RetryAfter time.Duration
}

// Allow checks if a request is allowed for the given key. It returns a Decision indicating whether the request is allowed, how many requests are remaining, and how long to wait before retrying.
func (l *Limiter) Allow(ctx context.Context, key string) (Decision, error) {
	res, err := tokenBucket.Run(ctx, l.rdb, []string{"ratelimit:" + key},
		l.limit, l.period.Milliseconds()).Int64Slice()
	if err != nil {
		return Decision{}, fmt.Errorf("rate limit %s: %w", key, err)
	}

	return Decision{
		Allowed:    res[0] == 1,
		Remaining:  int(res[1]),
		RetryAfter: time.Duration(res[2]) * time.Millisecond,
	}, nil
}

// Middleware returns an HTTP middleware that enforces the rate limit for the given key function. It sets the X-RateLimit-Limit, X-RateLimit-Remaining, and Retry-After headers in the response. If the request is not allowed, it returns a 429 Too Many Requests error.
func (l *Limiter) Middleware(keyFunc func(*http.Request) string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d, err := l.Allow(r.Context(), keyFunc(r))
			if err != nil {
				// Fail open: redis being down mustn't take whole API down.
				slog.WarnContext(r.Context(), "rate limiter unavailable, all requests allowed", "err", err)
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(l.limit))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(d.Remaining))
			if !d.Allowed {
				secs := math.Ceil(d.RetryAfter.Seconds()) // Round up to the nearest second
				w.Header().Set("Retry-After", strconv.Itoa(int(secs)))
				httpx.Error(w, r, errRateLimited)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// clientIP returns the IP address of the client making the request. It is used as the key for rate limiting by IP address. If the IP address cannot be determined, it returns the remote address of the request.
func clientIP(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	return "ip:" + ip
}

// userID returns the user ID of the authenticated user making the request. It is used as the key for rate limiting by user ID. If the user ID cannot be determined, it returns an empty string.
func userID(r *http.Request) string {
	id, _ := authn.UserID(r.Context())
	return "user:" + id.String()
}
