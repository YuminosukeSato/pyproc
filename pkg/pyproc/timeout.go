package pyproc

import (
	"context"
	"fmt"
	"time"
)

// TimeoutKind identifies the source of a timeout.
type TimeoutKind string

// Timeout kind constants identify the source of a timeout.
const (
	TimeoutKindContext   TimeoutKind = "Context"
	TimeoutKindPerCall   TimeoutKind = "PerCall"
	TimeoutKindTransport TimeoutKind = "Transport"
)

// TimeoutError represents a classified timeout error.
// It unwraps to context.DeadlineExceeded for errors.Is compatibility.
type TimeoutError struct {
	Kind    TimeoutKind
	Timeout time.Duration
	Cause   error
}

// Error returns a human-readable timeout error message.
func (e *TimeoutError) Error() string {
	if e == nil {
		return "timeout"
	}
	if e.Timeout > 0 {
		return fmt.Sprintf("%s timeout after %s", e.Kind, e.Timeout)
	}
	return fmt.Sprintf("%s timeout", e.Kind)
}

// Unwrap returns the underlying cause.
func (e *TimeoutError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func newTimeoutError(kind TimeoutKind, timeout time.Duration, cause error) *TimeoutError {
	return &TimeoutError{
		Kind:    kind,
		Timeout: timeout,
		Cause:   cause,
	}
}

// callTimeoutBudget measures the full interval from call start, even after the deadline passes.
func callTimeoutBudget(callStartedAt, deadline time.Time) time.Duration {
	if deadline.IsZero() {
		return 0
	}
	budget := deadline.Sub(callStartedAt)
	if budget < 0 {
		return 0
	}
	return budget
}

// effectiveDeadline returns the earliest deadline based on context, per-call, and transport defaults.
// The returned kind indicates which source won.
func effectiveDeadline(ctx context.Context, callStartedAt time.Time, perCallTimeout *time.Duration, transportTimeout time.Duration) (time.Time, TimeoutKind, bool) {
	var (
		earliestDeadline time.Time
		timeoutKind      TimeoutKind
		hasDeadline      bool
	)

	if ctxDeadline, hasCtxDeadline := ctx.Deadline(); hasCtxDeadline {
		earliestDeadline = ctxDeadline
		timeoutKind = TimeoutKindContext
		hasDeadline = true
	}

	if perCallTimeout != nil {
		perCallDeadline := callStartedAt.Add(*perCallTimeout)
		if !hasDeadline || perCallDeadline.Before(earliestDeadline) {
			earliestDeadline = perCallDeadline
			timeoutKind = TimeoutKindPerCall
			hasDeadline = true
		}
	}

	if transportTimeout > 0 {
		transportDeadline := callStartedAt.Add(transportTimeout)
		if !hasDeadline || transportDeadline.Before(earliestDeadline) {
			earliestDeadline = transportDeadline
			timeoutKind = TimeoutKindTransport
			hasDeadline = true
		}
	}

	return earliestDeadline, timeoutKind, hasDeadline
}

func timeoutErrorForContext(ctx context.Context, callStartedAt time.Time) error {
	if ctx.Err() != context.DeadlineExceeded {
		return ctx.Err()
	}
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		return newTimeoutError(TimeoutKindContext, 0, context.DeadlineExceeded)
	}
	return newTimeoutError(TimeoutKindContext, callTimeoutBudget(callStartedAt, deadline), context.DeadlineExceeded)
}
