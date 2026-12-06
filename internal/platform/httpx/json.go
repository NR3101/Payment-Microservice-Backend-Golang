package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
)

// maxBodyBytes defines the maximum size of the request body that can be read. It is set to 1 MB (1 << 20 bytes) to prevent excessively large request bodies from being processed, which could lead to resource exhaustion or denial of service attacks.
const maxBodyBytes = 1 << 20 // 1 MB

// WriteJSON writes the provided value as a JSON response to the client. It marshals the value into JSON format and sends it with the specified HTTP status code. If there is an error during JSON encoding, it calls the Error function to handle the error and send an appropriate error response to the client.
func WriteJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		Error(w, r, fmt.Errorf("encode response: %w", err))
		return
	}

	writeBody(w, status, body)
}

// writeBody writes the provided byte slice as the response body to the client. It sets the "Content-Type" header to "application/json", writes the specified HTTP status code, and appends a newline character to the response body for better readability in logs or terminal output.
func writeBody(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(append(body, '\n'))
}

// DecodeJSON reads the JSON request body and decodes it into the provided destination structure. It enforces a maximum body size limit, disallows unknown fields, and ensures that the request body contains only a single JSON object. If any decoding errors occur, it returns an appropriate error message indicating the issue with the request body.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return decodeError(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return badRequest("body must only contain a single JSON object")
	}
	return nil
}

// requestError represents an error that occurs during request processing. It contains the HTTP status code, an error code, and a message describing the error. This struct is used to provide detailed information about request-related errors to clients.
type requestError struct {
	status int
	code   string
	msg    string
}

// Error implements the error interface for requestError. It returns the error message associated with the request error, allowing it to be used as a standard error type in Go.
func (e *requestError) Error() string {
	return e.msg
}

// badRequest creates a new requestError with a status code of 400 (Bad Request) and the provided error message. It is used to indicate that the client's request was invalid or malformed.
func badRequest(msg string) error {
	return &requestError{http.StatusBadRequest, "bad_request", msg}
}

// NewError creates a new requestError with the specified HTTP status code, error code, and message. It allows for the creation of custom error responses to be sent to clients based on specific error conditions encountered during request processing.
func NewError(status int, code, msg string) error {
	return &requestError{status, code, msg}
}

// decodeError analyzes the provided error and determines the appropriate response based on the type of error encountered during JSON decoding. It handles various scenarios, such as empty request bodies, malformed JSON, type mismatches, unknown fields, and request body size limits. Depending on the specific error, it returns a corresponding requestError with an appropriate status code and message to inform the client about the issue with their request.
func decodeError(err error) error {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var sizeErr *http.MaxBytesError

	switch {
	case errors.Is(err, io.EOF):
		return badRequest("body must not be empty")
	case errors.As(err, &syntaxErr):
		return badRequest(fmt.Sprintf("malformed JSON (at position %d)", syntaxErr.Offset))
	case errors.Is(err, io.ErrUnexpectedEOF):
		return badRequest("malformed JSON")
	case errors.As(err, &typeErr):
		return badRequest(fmt.Sprintf("field %q must be of type %s", typeErr.Field, typeErr.Type))
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return badRequest(strings.TrimPrefix(err.Error(), "json: "))
	case errors.As(err, &sizeErr):
		msg := fmt.Sprintf("body must not be larger than %d bytes", sizeErr.Limit)
		return &requestError{http.StatusRequestEntityTooLarge, "body_too_large", msg}
	default:
		return badRequest("invalid JSON body")
	}
}

// Recover is a middleware that recovers from panics during HTTP request processing. It logs the panic details, including the stack trace, and sends a standardized internal server error response to the client. This middleware helps prevent the application from crashing due to unexpected errors and provides a consistent error response for clients.
func Recover(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				if v == http.ErrAbortHandler {
					panic(v)
				}

				logger.ErrorContext(r.Context(), "panic recovered",
					"panic", v,
					"stack", string(debug.Stack()),
				)
				writeError(w, r, http.StatusInternalServerError, errorDetail{
					Code:    "internal",
					Message: "internal server error",
				})
			}()
			next.ServeHTTP(w, r)
		})
	}
}
