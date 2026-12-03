package httpx

import (
	"net/http"
	"strconv"

	"github.com/NR3101/payments/internal/platform/apperr"
)

// HandlerFunc is a custom HTTP handler function type that returns an error. It allows for centralized error handling in HTTP handlers.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// ServeHTTP implements the http.Handler interface for HandlerFunc. It calls the handler function and handles any errors returned by it.
func (h HandlerFunc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h(w, r); err != nil {
		Error(w, r, err)
	}
}

// QueryInt retrieves an integer query parameter from the HTTP request. If the parameter is not present, it returns the provided default value. If the parameter is present but cannot be converted to an integer, it returns a validation error.
func QueryInt(r *http.Request, key string, def int) (int, error) {
	q := r.URL.Query().Get(key)
	if q == "" {
		return def, nil
	}
	n, err := strconv.Atoi(q)
	if err != nil {
		var v apperr.ValidationError
		v.Add(key, "must be a whole number")
		return 0, v.Err()
	}
	return n, nil
}
