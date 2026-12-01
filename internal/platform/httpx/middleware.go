package httpx

import (
	"net/http"
	"slices"
)

// Middleware is a function that wraps an http.Handler with additional functionality.
type Middleware func(handler http.Handler) http.Handler

// Chain applies a list of middlewares to an http.Handler in the order they are provided.
func Chain(handler http.Handler, middlewares ...Middleware) http.Handler {
	for _, m := range slices.Backward(middlewares) {
		handler = m(handler)
	}
	return handler
}
