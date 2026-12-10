package grpcx

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/NR3101/payments/internal/platform/idempotency"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/protoadapt"
)

// Domain is the error domain for all errors returned by the payments service.
const Domain = "payments"

// ToStatus converts an error to a gRPC status code. It returns a status.Status object that contains the appropriate gRPC status code and any additional details about the error.
func ToStatus(err error) *status.Status {
	if s, ok := status.FromError(err); ok {
		return s
	}
	var valErr *apperr.ValidationError
	var ruleErr *apperr.RuleError
	switch {
	case errors.As(err, &valErr):
		return withDetails(codes.InvalidArgument, err.Error(), fieldViolations(valErr))
	case errors.As(err, &ruleErr):
		return withDetails(codes.FailedPrecondition, err.Error(),
			&errdetails.ErrorInfo{Reason: ruleErr.Code, Domain: Domain})
	case errors.Is(err, apperr.ErrNotFound):
		return status.New(codes.NotFound, err.Error())
	case errors.Is(err, apperr.ErrConflict):
		return status.New(codes.AlreadyExists, err.Error())
	case errors.Is(err, apperr.ErrUnauthenticated):
		return status.New(codes.Unauthenticated, err.Error())
	case errors.Is(err, idempotency.ErrKeyRefused):
		return status.New(codes.FailedPrecondition, err.Error())
	case errors.Is(err, idempotency.ErrInProgress):
		return status.New(codes.Aborted, err.Error())
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return status.FromContextError(err)
	default:
		return status.New(codes.Internal, err.Error())

	}
}

// withDetails creates a new gRPC status.Status object with the given code, message, and details. If there is an error while creating the status, it returns a new status.Status object with the given code and message.
func withDetails(code codes.Code, msg string, details ...protoadapt.MessageV1) *status.Status {
	s, err := status.New(code, msg).WithDetails(details...)
	if err != nil {
		return status.New(code, msg) // only for code OK, which we never use
	}
	return s
}

// fieldViolations creates a new errdetails.BadRequest object with the field violations from the given validation error.
func fieldViolations(v *apperr.ValidationError) *errdetails.BadRequest {
	br := &errdetails.BadRequest{}
	for _, f := range slices.Sorted(maps.Keys(v.Fields)) {
		br.FieldViolations = append(br.FieldViolations, &errdetails.BadRequest_FieldViolation{
			Field:       f,
			Description: v.Fields[f],
		})
	}
	return br
}
