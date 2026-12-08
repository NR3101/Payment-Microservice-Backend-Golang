package apperr

import (
	"errors"
	"maps"
	"slices"
	"strings"
)

var (
	ErrNotFound        = errors.New("not found")
	ErrConflict        = errors.New("conflict")
	ErrUnauthenticated = errors.New("unauthenticated")
)

// ValidationError represents an error that occurs when validating input data. It contains a map of field names to their corresponding validation error messages.
type ValidationError struct {
	Fields map[string]string
}

// Add adds a validation error for a specific field. If the Fields map is nil, it initializes it before adding the error message.
func (v *ValidationError) Add(field, problem string) {
	if v.Fields == nil {
		v.Fields = make(map[string]string)
	}
	v.Fields[field] = problem
}

// Err returns an error if there are any validation errors present. If there are no validation errors, it returns nil.
func (v *ValidationError) Err() error {
	if len(v.Fields) == 0 {
		return nil
	}
	return v
}

// Error implements the error interface for ValidationError. It returns a string representation of the validation errors, listing the field names that have validation issues in sorted order.
func (v *ValidationError) Error() string {
	fields := slices.Sorted(maps.Keys(v.Fields))
	return "invalid input: " + strings.Join(fields, ", ")
}

// RuleError represents an error that occurs when a specific business rule is violated. It contains a code and a message describing the rule violation. This struct is used to provide detailed information about rule-related errors to clients.
type RuleError struct {
	Code    string
	Message string
}

func NewRule(code, message string) *RuleError {
	return &RuleError{
		Code:    code,
		Message: message,
	}
}

// Error implements the error interface for RuleError. It returns the error message associated with the rule violation, allowing it to be used as a standard error type in Go.
func (e *RuleError) Error() string {
	return e.Message
}
