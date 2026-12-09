package domain

import (
	"context"
	"errors"
	"fmt"
)

var (
	// ErrForbidden is returned when an authenticated caller lacks permission
	// for a privileged mutation (maps to HTTP 403).
	ErrForbidden = errors.New("forbidden")

	// ErrLastAdmin protects against removing the final administrator.
	ErrLastAdmin = errors.New("cannot disable or demote the last administrator")

	// ErrWeakPassword is returned when a password does not meet policy.
	ErrWeakPassword = errors.New("password does not meet the current policy")

	// ErrAdminExists is returned by bootstrap when an administrator already exists.
	ErrAdminExists = errors.New("administrator already exists")

	// ErrNotFound is returned when a mutation or lookup targets a missing row.
	ErrNotFound = errors.New("not found")

	// ErrConflict is returned when a unique/natural-key constraint would be violated
	// (maps to HTTP 409).
	ErrConflict = errors.New("conflict")

	// ErrInvalidAuditFilter is returned when list filters are outside the allowlist.
	ErrInvalidAuditFilter = errors.New("invalid audit filter")

	// ErrInvalidSettings is returned when a settings payload fails allowlist or schema checks (maps to HTTP 422).
	ErrInvalidSettings = errors.New("invalid settings")

	// ErrStaleVersion is returned when an optimistic-concurrency token does not match (maps to HTTP 409).
	ErrStaleVersion = errors.New("stale version")
)

// ErrorClass describes err for logs without its text, which may carry
// personal data (a mail server reply echoes the recipient): "timeout",
// "canceled", or the Go type of the innermost error.
func ErrorClass(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return fmt.Sprintf("%T", err)
		}
		err = next
	}
}
