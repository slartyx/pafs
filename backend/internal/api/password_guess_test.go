package api_test

import (
	"fmt"
	"testing"
)

// A stolen session must not help to find the login password: both places that compare a password
// with it stop after a few tries.
func TestPasswordGuessing(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	for i := range 5 {
		e.json("PUT", "/api/me/subsonic", map[string]string{"password": fmt.Sprintf("app-guess-%d", i)}, 200, nil)
	}
	e.json("PUT", "/api/me/subsonic", map[string]string{"password": "tester-password"}, 429, nil)

	change := func(current string, want int) {
		t.Helper()
		e.json("POST", "/api/auth/password", map[string]string{"current": current, "new": "another-password"}, want, nil)
	}
	for i := range 5 {
		change(fmt.Sprintf("guess-%d", i), 403)
	}
	change("tester-password", 429)
}
