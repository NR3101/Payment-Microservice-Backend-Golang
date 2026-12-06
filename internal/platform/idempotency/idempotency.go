package idempotency

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/NR3101/payments/internal/platform/httpx"
)

const (
	KeyHeader      = "Idempotency-Key"
	ReplayedHeader = "Idempotent-Replayed"
)

var (
	ErrKeyRequired = httpx.NewError(http.StatusBadRequest, "idempotency_key_required", "requests that modify state must include an Idempotency-Key header, of 1 to 255 characters")
	ErrKeyRefused  = httpx.NewError(http.StatusUnprocessableEntity, "idempotency_key_refused", "the provided Idempotency-Key has already been used for a different request")
	ErrInProgress  = httpx.NewError(http.StatusConflict, "request_in_progress", "a request with the this Idempotency-Key is still in progress, retry later")
)

// Key represents the unique identifier for an idempotent request. It consists of a scope, a value, and a fingerprint.
type Key struct {
	Scope string
	Value string
	//fingerprint is a hash of the request method, path, and body to ensure that the same key is not reused for different requests
	Fingerprint []byte
}

// NewKey creates a new Key instance based on the provided HTTP request, scope, and request body. It extracts the Idempotency-Key from the request header, generates a fingerprint based on the request method, path, and body, and returns a Key struct. If the Idempotency-Key is missing or exceeds 255 characters, it returns an error.
func NewKey(r *http.Request, scope string, req any) (Key, error) {
	value := r.Header.Get(KeyHeader)
	if value == "" || len(value) > 255 {
		return Key{}, ErrKeyRequired
	}

	fp, err := Fingerprint(r.Method, r.URL.Path, req)
	if err != nil {
		return Key{}, err
	}

	return Key{
		Scope:       scope,
		Value:       value,
		Fingerprint: fp,
	}, nil
}

// Fingerprint generates a unique fingerprint for the given HTTP request method, path, and request body. It creates a SHA-256 hash of the concatenated method, path, and JSON-encoded request body. This fingerprint is used to ensure that the same Idempotency-Key is not reused for different requests with different payloads.
func Fingerprint(method, path string, req any) ([]byte, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("fingerprint: %w", err)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s %s\n", method, path)
	h.Write(body)
	return h.Sum(nil), nil
}

// Response represents the response to be sent back to the client for an idempotent request. It contains the HTTP status code, the response body, and a flag indicating whether the response was replayed from a previous request.
type Response struct {
	Status   int
	Body     []byte
	Replayed bool
}

// JSON creates a new Response instance with the provided HTTP status code and value. It marshals the value into JSON format and appends a newline character to the response body for better readability in logs or terminal output. If there is an error during JSON encoding, it returns an error indicating the issue.
func JSON(status int, v any) (Response, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return Response{}, fmt.Errorf("encode response: %w", err)
	}
	return Response{
		Status: status,
		Body:   append(body, '\n'),
	}, nil
}

// Write writes the Response to the provided http.ResponseWriter. It sets the appropriate headers, including the "Content-Type" header to "application/json", and writes the specified HTTP status code and response body. If the response was replayed from a previous request, it also sets the "Idempotent-Replayed" header to indicate that the response is a replayed result.
func (res Response) Write(w http.ResponseWriter) {
	if res.Replayed {
		w.Header().Set(ReplayedHeader, "true")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.Status)
	w.Write(res.Body)
}
