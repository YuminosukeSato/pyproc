package pyproc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTimeoutErrorMessagesAndUnwrap(t *testing.T) {
	var nilErr *TimeoutError
	if got := nilErr.Error(); got != "timeout" {
		t.Fatalf("unexpected nil error message: %s", got)
	}
	if nilErr.Unwrap() != nil {
		t.Fatal("expected nil unwrap for nil error")
	}

	err := &TimeoutError{
		Kind:    TimeoutKindContext,
		Timeout: 10 * time.Millisecond,
		Cause:   context.DeadlineExceeded,
	}
	if !strings.Contains(err.Error(), "Context timeout after") {
		t.Fatalf("unexpected error message: %s", err.Error())
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expected errors.Is to match context.DeadlineExceeded")
	}

	err.Timeout = 0
	if got := err.Error(); got != "Context timeout" {
		t.Fatalf("unexpected error message without timeout: %s", got)
	}
}

func TestCallTimeoutBudget(t *testing.T) {
	callStartedAt := time.Unix(0, 0)
	if got := callTimeoutBudget(callStartedAt, time.Time{}); got != 0 {
		t.Fatalf("expected zero duration for zero deadline, got %s", got)
	}

	if got := callTimeoutBudget(callStartedAt, callStartedAt.Add(-time.Second)); got != 0 {
		t.Fatalf("expected zero duration for negative deadline, got %s", got)
	}

	if got := callTimeoutBudget(callStartedAt, callStartedAt.Add(time.Second)); got != time.Second {
		t.Fatalf("expected 1s duration, got %s", got)
	}
}

func TestEffectiveDeadline(t *testing.T) {
	callStartedAt := time.Unix(0, 0)

	// Context deadline wins when shortest.
	ctxDeadline := callStartedAt.Add(50 * time.Millisecond)
	ctx, cancel := context.WithDeadline(context.Background(), ctxDeadline)
	t.Cleanup(cancel)
	perCallTimeout := 100 * time.Millisecond
	deadline, timeoutKind, hasDeadline := effectiveDeadline(ctx, callStartedAt, &perCallTimeout, 200*time.Millisecond)
	if !hasDeadline || timeoutKind != TimeoutKindContext || !deadline.Equal(ctxDeadline) {
		t.Fatalf("unexpected deadline selection: ok=%v kind=%s deadline=%v", hasDeadline, timeoutKind, deadline)
	}

	// Per-call wins when shortest.
	perCallTimeout = 20 * time.Millisecond
	deadline, timeoutKind, hasDeadline = effectiveDeadline(ctx, callStartedAt, &perCallTimeout, 200*time.Millisecond)
	if !hasDeadline || timeoutKind != TimeoutKindPerCall || !deadline.Equal(callStartedAt.Add(perCallTimeout)) {
		t.Fatalf("unexpected per-call deadline: ok=%v kind=%s deadline=%v", hasDeadline, timeoutKind, deadline)
	}

	// Transport wins when no context/per-call.
	deadline, timeoutKind, hasDeadline = effectiveDeadline(context.Background(), callStartedAt, nil, 30*time.Millisecond)
	if !hasDeadline || timeoutKind != TimeoutKindTransport || !deadline.Equal(callStartedAt.Add(30*time.Millisecond)) {
		t.Fatalf("unexpected transport deadline: ok=%v kind=%s deadline=%v", hasDeadline, timeoutKind, deadline)
	}

	// No deadlines at all.
	deadline, timeoutKind, hasDeadline = effectiveDeadline(context.Background(), callStartedAt, nil, 0)
	if hasDeadline || timeoutKind != "" || !deadline.IsZero() {
		t.Fatalf("expected no deadline, got ok=%v kind=%s deadline=%v", hasDeadline, timeoutKind, deadline)
	}
}

type expiredContextWithoutDeadline struct{}

func (expiredContextWithoutDeadline) Deadline() (time.Time, bool) { return time.Time{}, false }
func (expiredContextWithoutDeadline) Done() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}
func (expiredContextWithoutDeadline) Err() error { return context.DeadlineExceeded }
func (expiredContextWithoutDeadline) Value(_ interface{}) interface{} {
	return nil
}

func TestTimeoutErrorForContext(t *testing.T) {
	callStartedAt := time.Unix(0, 0)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := timeoutErrorForContext(canceledCtx, callStartedAt); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context canceled, got %v", err)
	}

	now := time.Now()
	expiredCtx, cancelDeadline := context.WithDeadline(context.Background(), now.Add(-50*time.Millisecond))
	t.Cleanup(cancelDeadline)
	timeoutErr := timeoutErrorForContext(expiredCtx, now.Add(-100*time.Millisecond))
	var classifiedTimeout *TimeoutError
	if !errors.As(timeoutErr, &classifiedTimeout) {
		t.Fatalf("expected TimeoutError, got %T", timeoutErr)
	}
	if classifiedTimeout.Kind != TimeoutKindContext {
		t.Fatalf("unexpected TimeoutError.Kind: %s", classifiedTimeout.Kind)
	}
	if classifiedTimeout.Timeout != 50*time.Millisecond {
		t.Fatalf("unexpected timeout duration: %s", classifiedTimeout.Timeout)
	}

	timeoutErr = timeoutErrorForContext(expiredContextWithoutDeadline{}, callStartedAt)
	if !errors.As(timeoutErr, &classifiedTimeout) {
		t.Fatalf("expected TimeoutError, got %T", timeoutErr)
	}
	if classifiedTimeout.Kind != TimeoutKindContext || classifiedTimeout.Timeout != 0 {
		t.Fatalf("unexpected timeout error for deadline-less context: %+v", classifiedTimeout)
	}
}
