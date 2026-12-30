// Package apierr defines the error model shared by every Spar package.
package apierr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// Code is a stable, machine-readable error category.
type Code string

const (
	Unreachable Code = "unreachable"
	Forbidden   Code = "forbidden"
	Conflict    Code = "conflict"
	NotFound    Code = "not_found"
	Invalid     Code = "invalid"
	AuthExpired Code = "auth_expired"
	Internal    Code = "internal"
	// Unavailable means a program or feature this needs is not present.
	Unavailable Code = "unavailable"
)

// Error is the error type returned across the backend/UI boundary.
type Error struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
}

// Error returns the JSON encoding of e.
func (e *Error) Error() string {
	b, err := json.Marshal(e)
	if err != nil {
		return fmt.Sprintf(`{"code":%q,"message":%q}`, Internal, "encode error")
	}
	return string(b)
}

// New builds an Error with a formatted message.
func New(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// FromK8s classifies err (typically from client-go) into an *Error.
// An *Error passes through unchanged.
func FromK8s(err error) *Error {
	if err == nil {
		return nil
	}
	var ae *Error
	if errors.As(err, &ae) {
		return ae
	}
	msg := err.Error()
	switch {
	case apierrors.IsForbidden(err):
		return New(Forbidden, "%s", msg)
	case apierrors.IsNotFound(err):
		return New(NotFound, "%s", msg)
	case apierrors.IsConflict(err):
		return New(Conflict, "%s", msg)
	case apierrors.IsUnauthorized(err):
		return New(AuthExpired, "%s", msg)
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return New(Invalid, "%s", msg)
	}
	var opErr *net.OpError
	var urlErr *url.Error
	if errors.As(err, &opErr) || errors.As(err, &urlErr) || errors.Is(err, context.DeadlineExceeded) {
		return New(Unreachable, "%s", msg)
	}
	return New(Internal, "%s", msg)
}

// As returns err as an *Error, wrapping other errors as Internal.
func As(err error) *Error {
	if err == nil {
		return nil
	}
	var ae *Error
	if errors.As(err, &ae) {
		return ae
	}
	return New(Internal, "%s", err.Error())
}
