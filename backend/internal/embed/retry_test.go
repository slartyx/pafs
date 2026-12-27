package embed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestAudioRetry(t *testing.T) {
	old := embedderWaits
	embedderWaits = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { embedderWaits = old }()

	var calls atomic.Int32
	var failFirst atomic.Int32
	failFirst.Store(2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= failFirst.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(AudioResult{Embedding: make([]float32, Dim)})
	}))
	defer srv.Close()
	c := NewClient(srv.URL)

	// two 503s, then an answer
	if _, err := audioRetry(context.Background(), c, []byte("x")); err != nil || calls.Load() != 3 {
		t.Fatalf("err %v after %d calls", err, calls.Load())
	}
	// it stays down: the error after the last wait
	calls.Store(0)
	failFirst.Store(10)
	if _, err := audioRetry(context.Background(), c, []byte("x")); err == nil || calls.Load() != 3 {
		t.Fatalf("err %v after %d calls", err, calls.Load())
	}
	// a refused excerpt is not asked again
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	})
	calls.Store(0)
	if _, err := audioRetry(context.Background(), c, []byte("x")); !BadInput(err) || calls.Load() != 1 {
		t.Fatalf("bad input: err %v after %d calls", err, calls.Load())
	}
	// an answer that is no JSON (NaN values, from a damaged track) counts as a refused excerpt
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Write([]byte(`{"embedding": [NaN, NaN]}`))
	})
	calls.Store(0)
	if _, err := audioRetry(context.Background(), c, []byte("x")); !BadInput(err) || calls.Load() != 1 {
		t.Fatalf("NaN answer: err %v after %d calls", err, calls.Load())
	}
	// a cut-off answer is an outage: asked again
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Write([]byte(`{"embedding": [0.1, `))
	})
	calls.Store(0)
	if _, err := audioRetry(context.Background(), c, []byte("x")); err == nil || BadInput(err) || calls.Load() != 3 {
		t.Fatalf("cut-off answer: err %v after %d calls", err, calls.Load())
	}
	// unreachable (nothing listens there any more)
	srv.Close()
	if _, err := audioRetry(context.Background(), c, []byte("x")); err == nil {
		t.Fatal("closed server answered")
	}
}
