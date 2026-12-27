package api

import (
	"testing"
	"time"

	"plainaudiofs/internal/auth"
)

// A Subsonic app keeps its user online while its report runs, and not longer.
func TestChatAppPlaying(t *testing.T) {
	h := newChatHub()
	u := auth.User{ID: 7, Username: "tester"}
	if !h.setAppPlaying(u, "Symfonium", &NowPlaying{TrackID: 1, Playing: true, DurationMs: 200_000, PositionMs: 50_000}) {
		t.Fatal("report refused")
	}
	list := h.snapshot()
	if len(list) != 1 || list[0].NowPlaying == nil || list[0].NowPlaying.TrackID != 1 {
		t.Fatalf("online: %+v", list)
	}
	h.mu.Lock()
	until := h.online[7].apps["Symfonium"].until
	h.mu.Unlock()
	if d := time.Until(until); d < 175*time.Second || d > 181*time.Second {
		t.Fatalf("shown for %v, want the rest of the track + %v", d, appGrace)
	}

	// a tab opens and closes meanwhile: the app keeps the user online
	sub := h.join(u, "tab1", true)
	h.leave(sub)
	h.mu.Lock()
	h.online[7].leave.Stop()
	h.online[7].leave = nil // as if the grace period ran out: the presence stays for the app
	h.online[7].apps["Symfonium"].until = time.Now().Add(-time.Second)
	h.mu.Unlock()
	h.expireApps(7)
	if list := h.snapshot(); len(list) != 0 {
		t.Fatalf("still online after the report ran out: %+v", list)
	}
	if len(h.playing()) != 0 {
		t.Fatal("still playing")
	}
}
