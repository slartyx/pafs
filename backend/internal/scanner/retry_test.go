package scanner

import (
	"context"
	"errors"
	"testing"
	"time"

	"plainaudiofs/internal/config"
)

func TestWithTimeout(t *testing.T) {
	v, err := withTimeout(50*time.Millisecond, func() (int, error) { return 7, nil })
	if v != 7 || err != nil {
		t.Fatalf("fast call: %v %v", v, err)
	}
	start := time.Now()
	_, err = withTimeout(50*time.Millisecond, func() (int, error) {
		time.Sleep(2 * time.Second) // a read hanging on a bad sector
		return 0, nil
	})
	if !errors.Is(err, errTimeout) || time.Since(start) > time.Second {
		t.Fatalf("hanging call: err %v after %v", err, time.Since(start))
	}
}

func TestRetryDoesNotRepeatTimeouts(t *testing.T) {
	calls := 0
	_, err := retry("x", func() (int, error) { calls++; return 0, errTimeout })
	if calls != 1 || !errors.Is(err, errTimeout) {
		t.Fatalf("calls %d err %v: a timed-out access must not be retried", calls, err)
	}
}

func TestEmergencyStopAfterMaxHung(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	r := &run{s: &Scanner{cfg: &config.Config{MaxHung: 3}}, cancel: cancel}
	r.hung("a")
	r.hung("b")
	if ctx.Err() != nil {
		t.Fatal("stopped too early")
	}
	r.hung("c")
	if !errors.Is(context.Cause(ctx), errShareHung) {
		t.Fatalf("cause %v, want errShareHung", context.Cause(ctx))
	}
}
