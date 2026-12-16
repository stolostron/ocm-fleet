package domain

import (
	"errors"
	"strings"
)

var (
	// ErrNotFound indicates that a requested resource does not exist.
	ErrNotFound = errors.New("not found")

	// ErrAlreadyExists indicates that a resource with the same identity
	// already exists.
	ErrAlreadyExists = errors.New("already exists")

	// ErrInvalidArgument indicates that a caller-provided value violates
	// a precondition.
	ErrInvalidArgument = errors.New("invalid argument")

	// ErrAlreadyRunning indicates that a workflow instance with the
	// same ID is already active. Callers should treat this as a no-op:
	// the running workflow will pick up any new generation when it
	// completes.
	ErrAlreadyRunning = errors.New("workflow already running")

	// ErrIllegalStateTransition indicates that a requested state
	// transition violates the entity's lifecycle rules (e.g.
	// transitioning a terminal delivery back to progressing).
	ErrIllegalStateTransition = errors.New("illegal state transition")

	// ErrAuthExpired indicates that a delivery agent's credentials
	// have expired or been invalidated. The orchestration layer
	// sets the fulfillment's pause reason so it waits for fresh
	// credentials.
	ErrAuthExpired = errors.New("delivery auth expired")

	// ErrStaleGeneration indicates that the client's expected
	// generation does not match the fulfillment's actual next
	// generation. This means the fulfillment was concurrently
	// modified and the client should re-fetch and retry.
	ErrStaleGeneration = errors.New("stale generation")

	// ErrUnimplemented indicates that the request is structurally
	// valid but names an operation the server doesn't perform yet.
	// Unlike ErrInvalidArgument, the request itself isn't malformed --
	// resubmitting it unchanged after the feature lands would succeed.
	ErrUnimplemented = errors.New("unimplemented")

	// ErrFulfillmentNotRunning indicates that a fulfillment has no
	// running workflow instance: it completed, or it never started.
	// Signals sent to it can never be observed, so a sender may treat
	// the obligation as delivered.
	ErrFulfillmentNotRunning = errors.New("fulfillment workflow is not running")

	// ErrPlacementUnresolved indicates that a placement strategy
	// cannot resolve against the targets it was given, for example a
	// static placement that names a target that is not among them.
	// Resolution depends only on the strategy and those targets, so
	// repeating it with the same input cannot succeed. It is not
	// terminal either: the orchestration waits, reloads the targets,
	// and resolves again.
	ErrPlacementUnresolved = errors.New("placement unresolved")
)

// terminalPrefix is the marker prepended to terminal errors.
// [IsTerminal] uses both type assertion and string matching so the
// classification survives serialization across process/engine boundaries.
const terminalPrefix = "terminal: "

// terminalError marks an error as non-retryable. The operation will
// never succeed without external intervention. Unclassified errors
// default to retryable.
type terminalError struct{ err error }

func (e *terminalError) Error() string { return terminalPrefix + e.err.Error() }
func (e *terminalError) Unwrap() error { return e.err }

// TerminalError wraps err as non-retryable. Returns nil if err is nil.
func TerminalError(err error) error {
	if err == nil {
		return nil
	}
	return &terminalError{err: err}
}

// IsTerminal reports whether any error in err's chain is terminal.
// It first checks the Go type chain (for in-process errors), then
// falls back to inspecting the error string for the terminal prefix
// (for errors that lost type information through serialization, e.g.
// durable workflow engine activity errors).
func IsTerminal(err error) bool {
	if _, ok := errors.AsType[*terminalError](err); ok {
		return true
	}
	return err != nil && strings.Contains(err.Error(), terminalPrefix)
}

// IsAuthExpired reports whether err indicates expired or missing
// delivery credentials. Like [IsTerminal], it checks the Go error
// chain first, then falls back to string matching so the
// classification survives serialization across workflow engine
// boundaries.
func IsAuthExpired(err error) bool {
	if errors.Is(err, ErrAuthExpired) {
		return true
	}
	return err != nil && strings.Contains(err.Error(), ErrAuthExpired.Error())
}

// IsPlacementUnresolved reports whether err indicates a placement that
// cannot resolve against the targets it was given. Like [IsTerminal],
// it checks the Go error chain first, then falls back to string
// matching so the classification survives serialization across
// workflow engine boundaries.
func IsPlacementUnresolved(err error) bool {
	if errors.Is(err, ErrPlacementUnresolved) {
		return true
	}
	return err != nil && strings.Contains(err.Error(), ErrPlacementUnresolved.Error())
}
