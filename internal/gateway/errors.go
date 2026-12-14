package gateway

import (
	"fmt"
	"net/http"

	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/NR3101/payments/internal/platform/httpx"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// These are errors that can be returned by the gateway service. They are used to translate gRPC errors to HTTP errors and to handle errors from the upstream services.
var (
	errRateLimited     = httpx.NewError(http.StatusTooManyRequests, "rate_limited", "too many requests, please try again after Retry-After seconds")
	errUpstreamTimeout = httpx.NewError(http.StatusGatewayTimeout, "upstream_timeout", "the service took too long to respond")
	errUpstreamDown    = httpx.NewError(http.StatusBadGateway, "upstream_unavailable", "the service is unavailable, please try again later")
)

// fromCode maps gRPC error codes to HTTP status codes and error codes. It is used to translate gRPC errors to HTTP errors.
var fromCode = map[codes.Code]struct {
	status int
	code   string
}{
	codes.InvalidArgument:    {http.StatusUnprocessableEntity, "invalid_input"},
	codes.FailedPrecondition: {http.StatusUnprocessableEntity, "failed_precondition"},
	codes.NotFound:           {http.StatusNotFound, "not_found"},
	codes.AlreadyExists:      {http.StatusConflict, "conflict"},
	codes.Aborted:            {http.StatusConflict, "request_in_progress"},
	codes.Unauthenticated:    {http.StatusUnauthorized, "unauthenticated"},
}

// fromRPC translates a gRPC error to an HTTP error. It uses the fromCode map to translate known gRPC error codes to HTTP status codes and error codes. If the gRPC error code is not known, it returns a generic HTTP 500 Internal Server Error.
func fromRPC(err error) error {
	s, ok := status.FromError(err)
	if err == nil || !ok {
		return err
	}

	switch s.Code() {
	case codes.DeadlineExceeded:
		return errUpstreamTimeout
	case codes.Unavailable:
		return fmt.Errorf("%w: %s", errUpstreamDown, s.Message())
	}

	to, known := fromCode[s.Code()]
	if !known {
		return fmt.Errorf("rpc %s: %s", s.Code(), s.Message())
	}
	for _, d := range s.Details() {
		switch d := d.(type) {
		case *errdetails.BadRequest:
			var v apperr.ValidationError
			for _, f := range d.FieldViolations {
				v.Add(f.GetField(), f.GetDescription())
			}
			if err := v.Err(); err != nil {
				return err
			}
		case *errdetails.ErrorInfo:
			to.code = d.GetReason()
		}
	}
	return httpx.NewError(to.status, to.code, s.Message())
}
