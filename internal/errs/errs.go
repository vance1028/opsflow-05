// Package errs defines the sentinel errors shared by every opsflow package.
//
// Callers are expected to classify failures with errors.Is against these
// sentinels instead of comparing message text, so wrapping layers must keep
// the error chain intact.
package errs

import "errors"

var (
	// ErrNotFound reports that a requested record does not exist.
	ErrNotFound = errors.New("record not found")

	// ErrConflict reports that a record with the same identity already exists.
	ErrConflict = errors.New("record already exists")

	// ErrInvalid reports a malformed or semantically invalid request payload.
	ErrInvalid = errors.New("invalid request")

	// ErrIllegalTransition reports a work order status change that the
	// lifecycle state machine forbids.
	ErrIllegalTransition = errors.New("illegal status transition")

	// ErrInsufficientStock reports that a warehouse cannot satisfy a
	// reservation with the quantity currently on hand.
	ErrInsufficientStock = errors.New("insufficient stock")

	// ErrClosed reports that a component was used after it was shut down.
	ErrClosed = errors.New("component closed")
)

// Permanent reports whether err describes a condition that keeps failing no
// matter how many times the operation is retried.
//
// The job runner uses it to decide between scheduling another attempt and
// giving up immediately, so every layer between the origin of the failure and
// this call has to preserve the wrapped chain.
func Permanent(err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound),
		errors.Is(err, ErrInvalid),
		errors.Is(err, ErrIllegalTransition),
		errors.Is(err, ErrConflict):
		return true
	default:
		return false
	}
}

// Retryable reports whether err is worth another attempt.
func Retryable(err error) bool {
	return err != nil && !Permanent(err)
}
