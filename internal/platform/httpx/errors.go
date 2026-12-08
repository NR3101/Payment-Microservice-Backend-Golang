package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/NR3101/payments/internal/platform/apperr"
)

// errorBody represents the structure of the error response body sent to clients. It contains an error field that holds detailed information about the error, including a code, message, request ID, and any relevant fields for validation errors.
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	RequestID string            `json:"request_id,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
}

// classify determines the appropriate HTTP status code and error code based on the provided error. It checks for specific error types, such as request errors, validation errors, and common application errors, and returns corresponding status codes and error codes for each case.
func classify(err error) (int, string) {
	var reqErr *requestError
	var valErr *apperr.ValidationError
	var ruleErr *apperr.RuleError

	switch {
	case errors.As(err, &reqErr):
		return reqErr.status, reqErr.code
	case errors.As(err, &valErr):
		return http.StatusUnprocessableEntity, "invalid_input"
	case errors.As(err, &ruleErr):
		return http.StatusUnprocessableEntity, ruleErr.Code
	case errors.Is(err, apperr.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, apperr.ErrConflict):
		return http.StatusConflict, "conflict"
	case errors.Is(err, apperr.ErrUnauthenticated):
		return http.StatusUnauthorized, "unauthenticated"
	default:
		return http.StatusInternalServerError, "internal"
	}
}

// Error sends an error response to the client based on the provided error. It classifies the error to determine the appropriate HTTP status code and error code, constructs an error detail object, and writes the error response in JSON format. If the error is a validation error, it includes the relevant field errors in the response. For server errors (status codes 500 and above), it logs the error details for debugging purposes.
func Error(w http.ResponseWriter, r *http.Request, err error) {
	status, code := classify(err)
	d := errorDetail{
		Code:    code,
		Message: err.Error(),
	}
	if valErr, ok := errors.AsType[*apperr.ValidationError](err); ok {
		d.Fields = valErr.Fields
	}
	if status >= 500 {
		slog.ErrorContext(r.Context(), "request failed", "err", err)
		d.Message = "internal server error"
	}
	writeError(w, r, status, d)
}

// writeError writes the error response to the client in JSON format. It includes the request ID in the error detail for tracking purposes. The function marshals the error detail into JSON and writes it to the response with the specified HTTP status code.
func writeError(w http.ResponseWriter, r *http.Request, status int, d errorDetail) {
	d.RequestID = RequestIDFrom(r.Context())
	body, _ := json.Marshal(errorBody{Error: d})
	writeBody(w, status, body)
}

// NotFound sends a standardized "not found" error response to the client. It constructs an error message indicating that the requested route was not found and calls the Error function to send the response with the appropriate status code and error details.
func NotFound(w http.ResponseWriter, r *http.Request) {
	Error(w, r, fmt.Errorf("route %w", apperr.ErrNotFound))
}
