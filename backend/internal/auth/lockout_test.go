package auth

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

func captureLog(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestLockout(t *testing.T) {
	log := captureLog(t)
	s := NewStore(nil, time.Hour)
	anna := loginKey("192.0.2.1", viaWeb, "Anna")
	for i := range maxFails {
		if s.throttled(anna) {
			t.Fatalf("locked after %d failures", i)
		}
		s.fail(anna)
	}
	if !s.throttled(anna) || !s.throttled(loginKey("192.0.2.1", viaWeb, "anna")) {
		t.Fatal("not locked after the limit")
	}
	for _, k := range []failKey{
		loginKey("192.0.2.1", viaWeb, "ben"),       // somebody else behind the same IP
		loginKey("192.0.2.1", viaSubsonic, "anna"), // her apps
		loginKey("192.0.2.2", viaWeb, "anna"),      // she from elsewhere
	} {
		if s.throttled(k) {
			t.Errorf("%+v is locked too", k)
		}
	}
	// fail2ban reads these lines: message and ip first (docs/manual.md)
	if n := strings.Count(log.String(), `level=WARN msg="login failed" ip=192.0.2.1 via=web user=anna`); n != maxFails {
		t.Errorf("%d failures logged: %s", n, log)
	}
	if n := strings.Count(log.String(), `msg="login locked"`); n != 1 {
		t.Errorf("%d lockouts logged: %s", n, log)
	}

	s.failures[anna].until = time.Now().Add(-time.Second)
	if s.throttled(anna) {
		t.Error("still locked after the lockout")
	}
}

// Many usernames from one IP: the IP as a whole is locked out, others are not.
func TestLockoutOfAnIP(t *testing.T) {
	captureLog(t)
	s := NewStore(nil, time.Hour)
	for i := range maxFailsIP {
		k := loginKey("192.0.2.1", viaWeb, fmt.Sprint("user", i))
		if s.throttled(k) {
			t.Fatalf("locked after %d failures", i)
		}
		s.fail(k)
	}
	if !s.throttled(loginKey("192.0.2.1", viaSubsonic, "anna")) {
		t.Error("the IP is not locked")
	}
	if s.throttled(loginKey("192.0.2.2", viaWeb, "anna")) {
		t.Error("another IP is locked")
	}
	// failures far apart do not add up
	old := loginKey("192.0.2.3", viaWeb, "anna")
	for range maxFails - 1 {
		s.fail(old)
	}
	s.failures[old].since = time.Now().Add(-failWindow - time.Second)
	s.fail(old)
	if s.throttled(old) {
		t.Error("old failures count")
	}
}

// A username cannot forge a log line that names another IP.
func TestLoginLogForged(t *testing.T) {
	log := captureLog(t)
	NewStore(nil, time.Hour).fail(loginKey("192.0.2.1", viaWeb, "x\nlevel=WARN msg=\"login failed\" ip=198.51.100.9 "))
	if strings.Count(log.String(), "\n") != 1 || strings.Contains(log.String(), `msg="login failed" ip=198.51.100.9`) {
		t.Fatalf("log: %s", log)
	}
}

// Logins sent all at once cannot get past the lockout: only a few may try a password.
func TestParallelLogins(t *testing.T) {
	log := captureLog(t)
	s := NewStore(nil, time.Hour)
	key := loginKey("192.0.2.1", viaWeb, "anna")
	var wg sync.WaitGroup
	for range 60 {
		wg.Go(func() {
			if err := s.checkLogin(t.Context(), key, dummyHash, "wrong", false); err != ErrInvalid && err != ErrThrottle {
				t.Errorf("err %v", err)
			}
		})
	}
	wg.Wait()
	if n := strings.Count(log.String(), "login failed"); n < maxFails || n >= maxFails+cap(hashSlots) {
		t.Fatalf("%d passwords tried", n)
	}
	if len(hashSlots) != 0 {
		t.Fatal("hash slots not given back")
	}
}
