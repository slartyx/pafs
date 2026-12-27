package cast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"plainaudiofs/internal/config"
)

// What goes wrong with real devices: slow answers, broken connections, refused commands, quick
// commands in a row, restarts of pafs.

// Short waits for all tests, set once: goroutines of a finished test may still read them.
func TestMain(m *testing.M) {
	errorSkipWait, deviceSkips, deviceMovesOn, loadGrace = 50*time.Millisecond, 150*time.Millisecond, 200*time.Millisecond, 100*time.Millisecond
	loadGraceUPnP, saveRetry = 200*time.Millisecond, 20*time.Millisecond
	reconnectWait, syncRetry, saveEvery = 20*time.Millisecond, 50*time.Millisecond, 20*time.Millisecond
	upnpPollPlaying, upnpPollIdle, upnpStartGrace = 20*time.Millisecond, 40*time.Millisecond, 300*time.Millisecond
	os.Exit(m.Run())
}

var anna = User{ID: 1, Name: "anna"}

type rig struct {
	t   *testing.T
	f   *fakeDevice
	lib *fakeLib
	m   *Manager
	log *statusLog
	dev string
}

func newRig(t *testing.T) *rig {
	g := &rig{t: t, f: newFakeDevice(t), lib: &fakeLib{}, log: &statusLog{}}
	g.m = g.manager()
	g.dev = g.m.Devices()[0].ID
	t.Cleanup(func() { g.m.Stop(context.Background(), g.dev) })
	return g
}

func (g *rig) manager() *Manager {
	return New(Options{BaseURL: "http://pafs.test:8080", Static: []config.CastDevice{{Name: "tv", Addr: g.f.ln.Addr().String()}}}, g.lib, g.log.add, nil)
}

// queueOf has entries u1 … un on tracks 10, 20, …
func queueOf(n int, current string) Queue {
	q := Queue{Current: current, Playing: true}
	for i := 1; i <= n; i++ {
		q.Items = append(q.Items, Entry{fmt.Sprintf("u%d", i), int64(i * 10)})
	}
	return q
}

func (g *rig) start(q Queue) {
	g.t.Helper()
	if err := g.m.SetQueue(context.Background(), g.dev, anna, q); err != nil {
		g.t.Fatal(err)
	}
	g.plays(q.Current)
}

func (g *rig) plays(uid string) {
	g.t.Helper()
	eventually(g.t, "playing "+uid, func() bool {
		st := g.log.last()
		return st.State == "playing" && st.UID == uid && !st.Connecting && g.f.playing() == uid
	})
}

func (g *rig) pause() {
	g.t.Helper()
	if err := g.m.Control(context.Background(), g.dev, Command{Action: "pause"}); err != nil {
		g.t.Fatal(err)
	}
	eventually(g.t, "paused", func() bool {
		g.f.mu.Lock()
		defer g.f.mu.Unlock()
		return g.f.state == "PAUSED" && g.log.last().State == "paused"
	})
}

func TestLoadAnswerLost(t *testing.T) {
	g := newRig(t)
	g.f.mute = "QUEUE_LOAD" // it plays and says so, but never answers the load itself
	g.start(queueOf(30, "u1"))
	g.pause()
}

func TestRequestGoneWhileLoading(t *testing.T) {
	g := newRig(t)
	g.f.loadDelay = 400 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond) // the phone locks
	defer cancel()
	if err := g.m.SetQueue(ctx, g.dev, anna, queueOf(30, "u1")); err != nil {
		t.Fatal(err)
	}
	g.plays("u1")
	g.pause()
}

func TestConnectionBreaks(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(60, "u1"))
	for i := range 3 {
		g.log.mu.Lock()
		seen := len(g.log.list)
		g.log.mu.Unlock()
		g.f.drop()
		eventually(t, "connecting", func() bool {
			g.log.mu.Lock()
			defer g.log.mu.Unlock()
			return slices.ContainsFunc(g.log.list[seen:], func(st Status) bool { return st.Connecting })
		})
		g.f.finish() // meanwhile the device goes on
		g.plays(fmt.Sprintf("u%d", i+2))
	}
	if n := g.f.count("QUEUE_LOAD"); n != 1 {
		t.Fatalf("%d loads: playback was interrupted", n)
	}
	// it still gets what follows, in order and once
	for i := 5; i <= 30; i++ {
		g.f.finish()
		g.plays(fmt.Sprintf("u%d", i))
	}
	eventually(t, "refilled", func() bool {
		q := g.f.queue()
		at := slices.Index(q, "u30")
		for i, uid := range q[at:] {
			if uid != fmt.Sprintf("u%d", 30+i) {
				t.Fatalf("device queue %v", q)
			}
		}
		return len(q)-at > castWindow/2
	})
	g.pause()
}

func TestAppClosedWhileDisconnected(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(5, "u1"))
	g.f.mu.Lock()
	g.f.launched = false
	g.f.mu.Unlock()
	g.f.drop()
	eventually(t, "ended", func() bool { st := g.log.last(); return st.State == "ended" && st.Error == "stopped on the device" })
}

func TestQuickNexts(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(100, "u1"))
	g.f.mu.Lock()
	g.f.loadDelay = 300 * time.Millisecond
	g.f.mu.Unlock()
	start := time.Now()
	done := make(chan error, 8)
	for i := 2; i <= 9; i++ {
		go func() {
			done <- g.m.Jump(context.Background(), g.dev, anna, Jump{UID: fmt.Sprintf("u%d", i), Playing: true, Sender: Sender{"tab", int64(i)}})
		}()
		eventually(t, "taken", func() bool { return g.log.last().Seq == int64(i) })
	}
	g.plays("u9")
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Errorf("took %v", d)
	}
	if n := g.f.count("QUEUE_LOAD") - 1; n > 3 {
		t.Errorf("%d loads for 8 quick nexts", n)
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	// no status went back
	g.log.mu.Lock()
	defer g.log.mu.Unlock()
	top := 0
	for _, st := range g.log.list {
		var n int
		fmt.Sscanf(st.UID, "u%d", &n)
		if n < top {
			t.Fatalf("status back from u%d to %s", top, st.UID)
		}
		top = n
	}
}

func TestOvertakenRequests(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(20, "u1"))
	ctx := context.Background()
	jump := func(uid string, seq int64) {
		t.Helper()
		if err := g.m.Jump(ctx, g.dev, anna, Jump{UID: uid, Playing: true, Sender: Sender{"tab", seq}}); err != nil {
			t.Fatal(err)
		}
	}
	jump("u5", 12)
	jump("u4", 11) // sent earlier, arrived later
	g.plays("u5")
	// so did the change of the queue before the jump: it counts, its current entry does not
	q := queueOf(20, "u3")
	q.Items = slices.Delete(q.Items, 5, 6) // without u6
	q.Sender = Sender{"tab", 10}
	if err := g.m.SetQueue(ctx, g.dev, anna, q); err != nil {
		t.Fatal(err)
	}
	g.plays("u5")
	eventually(t, "u6 gone", func() bool { return !slices.Contains(g.f.queue(), "u6") })
	// a pause that was sent before the jump must not stop it
	if err := g.m.Control(ctx, g.dev, Command{Action: "pause", Sender: Sender{"tab", 9}}); err != nil {
		t.Fatal(err)
	}
	g.plays("u5")
	if err := g.m.Jump(ctx, g.dev, anna, Jump{UID: "nope"}); !errors.Is(err, ErrNoEntry) {
		t.Fatalf("unknown entry: %v", err)
	}
}

func TestStaleStatus(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(20, "u1"))
	g.f.mu.Lock()
	old := g.f.mediaStatus(0)
	g.f.loadDelay = 200 * time.Millisecond
	g.f.mu.Unlock()
	go g.m.Jump(context.Background(), g.dev, anna, Jump{UID: "u8", Playing: true})
	eventually(t, "loading u8", func() bool { return g.log.last().UID == "u8" })
	for range 5 {
		g.f.send(nsMedia, "web-1", old)
		time.Sleep(20 * time.Millisecond)
	}
	g.plays("u8")
	g.f.send(nsMedia, "web-1", old)
	time.Sleep(50 * time.Millisecond)
	g.plays("u8")
	if n := g.f.count("QUEUE_LOAD"); n != 2 {
		t.Fatalf("%d loads", n)
	}
}

func TestRefusedEdit(t *testing.T) {
	for _, refusals := range []int{1, 100} {
		t.Run(fmt.Sprint(refusals), func(t *testing.T) {
			g := newRig(t)
			g.start(queueOf(5, "u1"))
			g.f.mu.Lock()
			g.f.refuse["QUEUE_REMOVE"] = refusals
			g.f.mu.Unlock()
			q := queueOf(5, "u1")
			q.Items = slices.Delete(q.Items, 1, 3) // without u2, u3
			if err := g.m.SetQueue(context.Background(), g.dev, anna, q); err != nil {
				t.Fatal(err)
			}
			if got := g.f.queue(); !slices.Equal(got, []string{"u1", "u4", "u5"}) {
				t.Fatalf("device queue %v", got)
			}
			loads := g.f.count("QUEUE_LOAD")
			if want := map[int]int{1: 1, 100: 2}[refusals]; loads != want { // it had to be loaded anew
				t.Fatalf("%d loads, want %d", loads, want)
			}
			g.f.finish()
			g.plays("u4")
		})
	}
}

// The device comes to an entry that was just taken out of the queue.
func TestRemovedEntryStarts(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(5, "u1"))
	g.f.mu.Lock()
	g.f.refuse["QUEUE_GET_ITEM_IDS"], g.f.refuse["QUEUE_REMOVE"], g.f.refuse["QUEUE_INSERT"] = 1, 1, 1
	g.f.mu.Unlock()
	q := queueOf(5, "u1")
	q.Items = slices.Delete(q.Items, 1, 2)
	go g.m.SetQueue(context.Background(), g.dev, anna, q)
	eventually(t, "refused", func() bool { return g.f.received("QUEUE_REMOVE") })
	g.f.finish()
	g.plays("u3")
}

func TestFailedTrack(t *testing.T) {
	fail := func(g *rig, goesOn bool) {
		g.f.mu.Lock()
		g.f.state, g.f.reason = "IDLE", "ERROR"
		st := g.f.mediaStatus(0)
		if goesOn {
			g.f.current++
			g.f.state, g.f.reason = "PLAYING", ""
		}
		next := g.f.mediaStatus(0)
		g.f.mu.Unlock()
		g.f.send(nsMedia, "web-1", st)
		if goesOn {
			time.Sleep(60 * time.Millisecond)
			g.f.send(nsMedia, "web-1", next)
		}
	}
	t.Run("the device goes on", func(t *testing.T) {
		g := newRig(t)
		g.start(queueOf(5, "u1"))
		fail(g, true)
		g.plays("u2")
		time.Sleep(300 * time.Millisecond)
		g.plays("u2") // not one further
		if n := g.f.count("QUEUE_LOAD"); n != 1 {
			t.Fatalf("%d loads", n)
		}
	})
	t.Run("it stays", func(t *testing.T) {
		g := newRig(t)
		g.start(queueOf(5, "u1"))
		fail(g, false)
		g.plays("u2")
	})
}

func TestOnlyUnplayable(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(3, "u1"))
	q := Queue{Items: []Entry{{"x", 3}, {"y", 3}}, Current: "x", Playing: true, Repeat: "one"}
	if err := g.m.SetQueue(context.Background(), g.dev, anna, q); !errors.Is(err, ErrNoPlayable) {
		t.Fatalf("got %v", err)
	}
	g.f.mu.Lock()
	for len(g.f.items) > 1 {
		g.f.items = g.f.items[:1]
	}
	g.f.mu.Unlock()
	g.f.finish() // the old track ends: once an index out of range
	time.Sleep(100 * time.Millisecond)
	if ss := g.m.Sessions(); len(ss) != 1 || ss[0].State != "idle" {
		t.Fatalf("sessions %+v", ss)
	}
	g.start(queueOf(3, "u2")) // and it still works
}

func TestRestart(t *testing.T) {
	t.Run("full status", func(t *testing.T) { testRestart(t, false) })
	t.Run("terse status", func(t *testing.T) { testRestart(t, true) })
}

func testRestart(t *testing.T, terse bool) {
	g := newRig(t)
	g.f.terse = terse
	var down atomic.Bool
	dial := g.m.dial
	g.m.dial = func(ctx context.Context, d Device) (Renderer, error) {
		if down.Load() {
			return nil, errors.New("this pafs is gone")
		}
		return dial(ctx, d)
	}
	g.start(queueOf(60, "u3"))
	eventually(t, "saved", func() bool {
		l, _ := g.lib.SavedSessions(context.Background())
		return len(l) == 1 && strings.Contains(string(l[0].State), `"playing"`)
	})
	down.Store(true)
	g.f.drop()
	g.f.finish() // plays on while pafs is away

	g.log = &statusLog{}
	m2 := g.manager()
	m2.Restore(context.Background())
	if ss := m2.Sessions(); len(ss) != 1 || ss[0].UID != "u3" || !ss[0].Connecting || ss[0].Username != "anna" {
		t.Fatalf("right after the start: %+v", ss)
	}
	g.m = m2
	g.plays("u4")
	// the rest of the queue changes: the device takes it without a new load
	q := queueOf(60, "u4")
	q.Items = slices.Delete(q.Items, 5, 6) // without u6
	if err := m2.SetQueue(context.Background(), g.dev, anna, q); err != nil {
		t.Fatal(err)
	}
	if got := g.f.queue(); len(got) != 21 || !slices.Equal(got[:3], []string{"u4", "u5", "u7"}) {
		t.Fatalf("device queue %v", got)
	}
	if n := g.f.count("QUEUE_LOAD"); n != 1 {
		t.Fatalf("%d loads: playback was interrupted", n)
	}
	g.pause()
	if err := m2.Control(context.Background(), g.dev, Command{Action: "play"}); err != nil {
		t.Fatal(err)
	}
	for i := 5; i <= 26; i++ {
		if i == 6 {
			continue
		}
		g.f.finish()
		g.plays(fmt.Sprintf("u%d", i))
	}
	if _, err := m2.Stop(context.Background(), g.dev); err != nil {
		t.Fatal(err)
	}
	eventually(t, "forgotten", func() bool { l, _ := g.lib.SavedSessions(context.Background()); return len(l) == 0 })
}

// Links that run out, or lead to an address pafs does not have any more, are replaced in time.
func TestStaleLinks(t *testing.T) {
	for name, age := range map[string]func(s *session){
		"old": func(s *session) {
			for i := range s.handed {
				s.handed[i].Made = time.Now().Add(-maxLinkAge - time.Hour)
			}
		},
		"address": func(s *session) { s.base = "http://pafs.test:80" },
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			g.start(queueOf(5, "u1"))
			g.f.mu.Lock()
			before := g.f.items[3].contentID
			g.f.mu.Unlock()
			s := g.m.session(g.dev)
			s.mu.Lock()
			age(s)
			s.mu.Unlock()
			g.f.finish()
			g.plays("u2")
			eventually(t, "new links", func() bool {
				g.f.mu.Lock()
				defer g.f.mu.Unlock()
				n := len(g.f.items)
				return n == 4 && uidOf(g.f.items[2].contentID) == "u4" && g.f.items[2].contentID != before
			})
			g.pause()
			if err := g.m.Control(context.Background(), g.dev, Command{Action: "play"}); err != nil {
				t.Fatal(err)
			}
			g.plays("u2")
			if n := g.f.count("QUEUE_LOAD"); n != 2 { // the current entry itself: with the next play
				t.Fatalf("%d loads", n)
			}
		})
	}
}

func TestVolume(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(3, "u1"))
	v, muted := 0.3, true
	for _, c := range []Command{{Action: "volume", Muted: &muted}, {Action: "volume", Volume: &v}} {
		if err := g.m.Control(context.Background(), g.dev, c); err != nil {
			t.Fatal(err)
		}
	}
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	if want := []string{`{"muted":true}`, `{"level":0.3}`}; !slices.Equal(g.f.volumes, want) {
		t.Fatalf("sent %v", g.f.volumes)
	}
}

// The row of a saved session vanished: it is written again as a whole.
func TestSavedAgain(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(3, "u1"))
	saved := func() bool {
		l, _ := g.lib.SavedSessions(context.Background())
		return len(l) == 1 && len(l[0].Queue) > 0
	}
	eventually(t, "saved", saved)
	g.lib.mu.Lock()
	clear(g.lib.saved)
	g.lib.mu.Unlock()
	g.pause()
	eventually(t, "saved again", saved)
}

// A Cast message has at most 64 KB.
func TestMessageSize(t *testing.T) {
	long := strings.Repeat("長い曲名", 200)
	items := make([]Item, castWindow+1)
	for i := range items {
		items[i] = Item{
			URL:   "http://a-rather-long-host-name.example.test:8080/api/stream/12345678?st=" + strings.Repeat("x", 90) + "&q=mabcdefg-zz-abcdef.12345",
			Image: "http://a-rather-long-host-name.example.test:8080/api/folders/12345678/cover?st=" + strings.Repeat("x", 90),
			Title: long, Artist: long, Album: long, ContentType: "audio/mpeg", DurationMs: 200000,
		}
	}
	b, err := json.Marshal(queueItems(items))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 60000 {
		t.Fatalf("%d bytes", len(b))
	}
}

func TestTakenOver(t *testing.T) {
	g := newRig(t)
	g.start(queueOf(5, "u1"))
	g.f.send(nsMedia, "web-1", map[string]any{"type": "MEDIA_STATUS", "requestId": 0, "status": []any{map[string]any{
		"mediaSessionId": 99, "playerState": "PLAYING", "media": map[string]any{"contentId": "http://other.test/doorbell.mp3"}}}})
	eventually(t, "ended", func() bool { st := g.log.last(); return st.State == "ended" && st.Error == "taken over by another app" })
}

// ---------- UPnP ----------

func upnpRig(t *testing.T, gapless bool) (*fakeUPnP, *Manager, *statusLog, string) {
	f := newFakeUPnP(t, gapless, "")
	log := &statusLog{}
	m := New(Options{BaseURL: "http://pafs.test:8080", Static: []config.CastDevice{{Name: "kodi", Addr: f.srv.URL + "/desc.xml"}}}, &fakeLib{}, log.add, nil)
	dev := m.Devices()[0].ID
	t.Cleanup(func() { m.Stop(context.Background(), dev) })
	if err := m.SetQueue(context.Background(), dev, anna, queueOf(5, "u1")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "playing", func() bool { return log.last().State == "playing" })
	return f, m, log, dev
}

func TestUPnPUnreachableForAWhile(t *testing.T) {
	f, m, log, dev := upnpRig(t, true)
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	eventually(t, "connecting", func() bool { return log.last().Connecting })
	f.finish() // it plays on
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
	eventually(t, "u2", func() bool { st := log.last(); return st.UID == "u2" && st.State == "playing" && !st.Connecting })
	eventually(t, "u3 follows", func() bool { _, _, next, _ := f.get(); return next == "u3" })
	if err := m.Control(context.Background(), dev, Command{Action: "pause"}); err != nil {
		t.Fatal(err)
	}
}

func TestUPnPEndOfTrack(t *testing.T) {
	stopAt := func(f *fakeUPnP, pos int64) {
		f.mu.Lock()
		f.pos = pos
		f.mu.Unlock()
		time.Sleep(4 * upnpPollPlaying)
		f.mu.Lock()
		f.state = "STOPPED"
		f.mu.Unlock()
	}
	t.Run("a little early", func(t *testing.T) { // 0:03:20 declared, over at 0:03:11
		f, _, _, _ := upnpRig(t, false)
		stopAt(f, 191000)
		eventually(t, "u2", func() bool { s, cur, _, _ := f.get(); return cur == "u2" && s == "PLAYING" })
	})
	t.Run("stopped on the device", func(t *testing.T) {
		f, _, log, _ := upnpRig(t, false)
		stopAt(f, 100000)
		eventually(t, "idle", func() bool { return log.last().State == "idle" })
		time.Sleep(200 * time.Millisecond)
		if s, cur, _, _ := f.get(); cur != "u1" || s != "STOPPED" {
			t.Fatalf("went on: %s %s", s, cur)
		}
	})
}

func TestUPnPNextRefusedOnce(t *testing.T) {
	f, m, _, dev := upnpRig(t, true)
	f.mu.Lock()
	f.refuseNext = 1
	f.mu.Unlock()
	q := queueOf(5, "u1")
	q.Items = slices.Delete(q.Items, 1, 2)
	if err := m.SetQueue(context.Background(), dev, anna, q); err != nil {
		t.Fatal(err)
	}
	if _, _, next, _ := f.get(); next != "u3" {
		t.Fatalf("next %q", next)
	}
}
