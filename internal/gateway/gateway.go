package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/NR3101/payments/internal/platform/authn"
	"github.com/NR3101/payments/internal/platform/httpx"
	"github.com/NR3101/payments/internal/wallet/walletclient"
	"github.com/redis/go-redis/v9"
)

// Config holds the configuration for the gateway service.
type Config struct {
	AuthURL   *url.URL             // URL of the auth service over HTTP
	Transfers *url.URL             // URL of the transfer service over HTTP
	Wallet    *walletclient.Client // Client for the wallet service over gRPC
	Verifier  *authn.Verifier
	Redis     *redis.Client // Redis client for caching and rate limiting
	IPLimit   int           // Request per minute for one IP address to public routes
	UserLimit int           // Request per minute for one user
	Origins   []string      // Allowed origins for CORS
	Logger    *slog.Logger
}

// How long each service gets to answer
const (
	authTimeout     = 5 * time.Second
	walletTimeout   = 3 * time.Second
	transferTimeout = 3 * time.Second
)

// New returns a new HTTP handler for the gateway service.
func New(cfg Config) http.Handler {
	// Rate limiters for public and private routes
	byIP := NewLimiter(cfg.Redis, cfg.IPLimit, time.Minute).Middleware(clientIP)
	byUser := NewLimiter(cfg.Redis, cfg.UserLimit, time.Minute).Middleware(userID)
	// Timeout middleware for public and private(with authentication) routes
	public := func(d time.Duration, h http.Handler) http.Handler {
		return httpx.Chain(h, byIP, timeout(d))
	}
	private := func(d time.Duration, h http.Handler) http.Handler {
		return httpx.Chain(h, cfg.Verifier.Require, byUser, timeout(d))
	}

	// Create a new ServeMux and register the health check endpoint, auth endpoints, and wallet endpoints with the appropriate middleware.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, r, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Register auth with a proxy to the auth service
	auth := newProxy(cfg.AuthURL)
	mux.Handle("POST /v1/auth/register", public(authTimeout, auth))
	mux.Handle("POST /v1/auth/login", public(authTimeout, auth))
	mux.Handle("POST /v1/auth/refresh", public(authTimeout, auth))
	mux.Handle("POST /v1/auth/", private(authTimeout, auth))

	// Register wallet with a proxy to the wallet service
	wallet := &walletAPI{client: cfg.Wallet}
	mux.Handle("POST /v1/wallets", private(walletTimeout, rpc(wallet.create)))
	mux.Handle("GET /v1/wallets/{id}", private(walletTimeout, rpc(wallet.get)))
	mux.Handle("GET /v1/wallets/{id}/balance", private(walletTimeout, rpc(wallet.balance)))
	mux.Handle("POST /v1/wallets/{id}/deposits", private(walletTimeout, rpc(wallet.deposit)))

	// Transfers are sagas now: so the transfer service runs them
	transfers := newProxy(cfg.Transfers)
	mux.Handle("POST /v1/transfers", private(transferTimeout, transfers))
	mux.Handle("GET /v1/transfers/{id}", private(transferTimeout, transfers))
	mux.HandleFunc("/", httpx.NotFound)

	// Chain the middleware and return the final handler
	return httpx.Chain(mux,
		httpx.RequestID,
		httpx.AccessLog(cfg.Logger),
		httpx.Recover(cfg.Logger),
		cors(cfg.Origins),
		limitBody(64<<10),
	)
}

// timeout gives each request a deadline which its context carries upstream. If the upstream service does not respond within the deadline, the request is canceled and a 504 Gateway Timeout is returned to the client.
func timeout(d time.Duration) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// limitBody returns a middleware that limits the size of the request body to maxBytes. If the request body exceeds the limit, it returns a 413 Request Entity Too Large error.
func limitBody(maxBytes int64) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			next.ServeHTTP(w, r)
		})
	}
}
