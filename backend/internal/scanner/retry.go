package scanner

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"time"
)

// Network shares drop out now and then ("Unerwarteter Netzwerkfehler" on SMB): a directory
// read or file open that fails is tried again after a pause before it counts as an error.
var retryDelays = []time.Duration{2 * time.Second, 8 * time.Second}

// errTimeout: the share did not answer within IOTimeout. Not retried: hammering a disk that
// hangs on a bad sector only makes it worse.
var errTimeout = errors.New("no answer from the share (timeout)")

// errShareHung stops the scan after MaxHung timeouts.
var errShareHung = errors.New("scan stopped: the share stopped answering (too many timeouts)")

// retry runs fn until it succeeds, the error is permanent (not found / no permission / timeout)
// or the delays are used up.
func retry[T any](what string, fn func() (T, error)) (T, error) {
	v, err := fn()
	for _, d := range retryDelays {
		if err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, errTimeout) {
			break
		}
		slog.Debug("retrying after error", "what", what, "in", d, "err", err)
		time.Sleep(d)
		v, err = fn()
	}
	return v, err
}

// withTimeout runs fn but stops waiting after d. A blocked system call cannot be cancelled: its
// goroutine finishes whenever the OS returns, the scan just does not wait for it.
func withTimeout[T any](d time.Duration, fn func() (T, error)) (T, error) {
	if d <= 0 {
		return fn()
	}
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := fn()
		ch <- result{v, err}
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-t.C:
		var zero T
		return zero, errTimeout
	}
}

// io runs a share access with the IO timeout and retries. Every timeout counts towards
// MaxHung; when that is reached the whole scan stops.
func (r *run) io(what string, fn func() error) error {
	_, err := retry(what, func() (struct{}, error) {
		return withTimeout(r.s.cfg.IOTimeout, func() (struct{}, error) { return struct{}{}, fn() })
	})
	if errors.Is(err, errTimeout) {
		r.hung(what)
	}
	return err
}

func (r *run) hung(what string) {
	n := r.hungCount.Add(1)
	slog.Warn("share access timed out", "what", what, "timeouts", n)
	if max := r.s.cfg.MaxHung; max > 0 && n >= int64(max) {
		r.cancel(errShareHung)
	}
}

// problem records a file or folder the scan could not read; the settings page lists them.
func (r *run) problem(path string, err error) {
	if r.problems.Add(1) > 1000 {
		return
	}
	if _, e := r.s.pool.Exec(context.Background(), `INSERT INTO scan_problems (scan_id, path, message) VALUES ($1, $2, $3)`,
		r.id, path, err.Error()); e != nil {
		slog.Debug("scan problem not stored", "err", e)
	}
}
