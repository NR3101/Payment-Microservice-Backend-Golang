package httpx

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"time"

	"github.com/NR3101/payments/internal/platform/logging"
)

const RequestIDHeader = "X-Request-ID"

type requestIDKey struct{}

// RequestID is a middleware that ensures each request has a unique request ID. It checks for an existing request ID in the request headers, validates it, and if it's not valid or missing, generates a new one. The request ID is then added to the request context and response headers for tracking purposes.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, id := WithRequestID(r.Context(), r.Header.Get(RequestIDHeader))
		w.Header().Set(RequestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// WithRequestID retrieves the request ID from the context or generates a new one if it's not present or invalid. It returns a new context with the request ID and the request ID itself.
func WithRequestID(ctx context.Context, id string) (context.Context, string) {
	if !validRequestID(id) {
		id = rand.Text()
	}
	ctx = context.WithValue(ctx, requestIDKey{}, id)
	return logging.With(ctx, slog.String("request_id", id)), id
}

// RequestIDFrom retrieves the request ID from the context. If no request ID is found, it returns an empty string.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// validRequestID checks if the provided request ID is valid. A valid request ID is a non-empty string with a maximum length of 64 characters, consisting only of alphanumeric characters, hyphens, and underscores.
func validRequestID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}

	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '-' || c == '_':
		default:
			return false
		}
	}
	return true
}

// statusRecorder is a wrapper around http.ResponseWriter that records the HTTP status code and the number of bytes written in the response. It is used to log the response details after the request has been processed.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

// WriteHeader records the HTTP status code and calls the underlying ResponseWriter's WriteHeader method. If the status code has already been set, it does not overwrite it.
func (r *statusRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

// Write writes the given bytes to the underlying ResponseWriter and records the number of bytes written.
func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// Unwrap returns the underlying http.ResponseWriter. This method is useful for accessing the original ResponseWriter when needed, such as for further processing or testing.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// AccessLog is a middleware that logs details about each HTTP request and its corresponding response. It records the request method, path, response status code, duration of the request, and the number of bytes written in the response. The log level is set to "info" for successful responses and "error" for server errors (status codes 500 and above).
func AccessLog(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)

			if rec.status == 0 {
				rec.status = http.StatusOK
			}
			level := slog.LevelInfo
			if rec.status >= 500 {
				level = slog.LevelError
			}
			logger.LogAttrs(r.Context(), level, "request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rec.status),
				slog.Duration("duration", time.Since(start)),
				slog.Int("bytes", rec.bytes))

		})
	}
}
