package cast

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A session is one device playing a queue. pafs owns the queue: the device gets a window (the
// current entry and the ones after it, so it preloads and plays on without a gap) and the session
// hands over more while the device moves on. Repeat and the order stay in pafs.
//
// Requests and device events only change what the session wants (load, next, play, seek); one
// goroutine, work, brings the device there. So a request never waits behind another one, of
// several quick ones only the last is carried out, and what fails is tried again. s.mu is never
// held while waiting for the device.

const (
	maxErrors   = 5  // failed tracks in a row before the session gives up
	pollEvery   = 10 // ticks (s) between status requests while playing
	opTimeout   = 15 * time.Second
	maxSyncs    = 3              // refused changes of the device queue before the current entry is loaded anew
	maxLinkAge  = 20 * time.Hour // the signed links work for 24 h
	windowPlays = 8 * time.Hour  // no more than this much ahead, for the same reason
	// Cast devices decode FLAC up to 96 kHz (Google's list of supported media)
	castMaxFlacRate = 96000
)

// replaceable in tests
var (
	errorSkipWait = 800 * time.Millisecond  // a failed track: the next one follows after
	deviceSkips   = 2500 * time.Millisecond // …when the device holds more it may go on itself
	deviceMovesOn = 3 * time.Second         // a finished track: by then the device plays the next one it holds
	loadGrace     = 300 * time.Millisecond  // a load that is overtaken gets this long to finish; Cast: a new one replaces it
	loadGraceUPnP = 1500 * time.Millisecond // …DLNA: commands cannot be taken back, and some devices mix them up
	reconnectFor  = 3 * time.Minute
	reconnectWait = 500 * time.Millisecond // doubled up to reconnectMax
	reconnectMax  = 15 * time.Second
	syncRetry     = time.Second
	saveEvery     = time.Second
	saveRetry     = 30 * time.Second // after an error
)

var errEnded = errors.New("session ended")

// waits are the requests waiting for one piece of work.
type waits []chan error

func (w waits) finish(err error) {
	for _, c := range w {
		c <- err // buffered, one result each
	}
}

type loadOp struct {
	posMs  int64
	play   bool
	tries  int
	done   waits
	start  time.Time
	cancel context.CancelFunc
}

type playOp struct {
	on   bool
	done waits
}

type seekOp struct {
	posMs int64
	done  waits
}

type nextOp struct {
	tries int
	after time.Time // not before
	done  waits
}

type session struct {
	m    *Manager
	dev  Device
	sid  string
	quit chan struct{}
	kick chan struct{}

	mu     sync.Mutex
	r      Renderer // nil while there is no connection
	base   string
	user   User
	queue  []Entry
	pos    map[string]int // uid -> index in queue
	tracks map[int64]Track
	cur    int // the entry to play
	repeat string

	// what the device was handed: handed[at] is what it is on. sending is the list a running
	// SetNext brings, the device may already be on one of its entries.
	handed  []Item
	at      int
	sending []Item
	n       int // makes every hand-over unique (the same entry twice on the device)

	// work to do; flight is the load that is being carried out
	load   *loadOp
	flight *loadOp
	next   *nextOp
	play   *playOp
	seek   *seekOp

	state  string
	posMs  int64
	posAt  time.Time
	durMs  int64
	volume float64
	muted  bool

	started  bool // the device took something: from now on a problem does not end the session
	restored bool
	lostAt   time.Time // connection lost since; zero = connected or never was
	stuck    string    // key of an entry that ended or failed: the next one is loaded when nothing moves
	failed   string    // key of the last failed entry
	errors   int
	listened time.Duration
	lastTick time.Time
	counted  string // key whose play was recorded
	ended    bool
	errMsg   string
	notice   string

	client                             string // the browser tab whose requests are numbered
	seq                                int64  // its last request, and the last one that set …
	seqQueue, seqEntry, seqPlay, seqAt int64  // … the queue, the entry, play or pause, the position

	saveQueue, saveState bool
	saveAfter            time.Time // not before (the last try failed)

	snapMu sync.Mutex
	snap   Status
	snapAt time.Time
}

func newSession(m *Manager, dev Device) *session {
	return &session{
		m: m, dev: dev, sid: rand.Text(), quit: make(chan struct{}), kick: make(chan struct{}, 1),
		tracks: map[int64]Track{}, volume: 1, state: "loading", snap: Status{DeviceID: dev.ID, Device: dev.Name, State: "loading", Volume: 1},
	}
}

func (s *session) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *session) later(d time.Duration) { time.AfterFunc(d, s.wake) }

// run does what comes with the clock: status requests, listening time, saving.
func (s *session) run() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	save := time.NewTicker(saveEvery)
	defer save.Stop()
	ticks := 0
	for {
		select {
		case <-s.quit:
			s.drop()
			return
		case <-save.C:
			s.save()
		case <-t.C:
			if ticks++; ticks%pollEvery == 0 {
				s.mu.Lock()
				r, active := s.r, s.active()
				s.mu.Unlock()
				if r != nil && active {
					r.Poll(context.Background())
				}
			}
			s.tick()
		}
	}
}

// listen hands on the events of one connection.
func (s *session) listen(r Renderer) {
	for ev := range r.Events() {
		s.handle(r, ev)
	}
}

func opCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), opTimeout)
}

// ---------- queue logic (s.mu held) ----------

func (s *session) playable(e Entry) bool {
	t, ok := s.tracks[e.TrackID]
	return ok && (s.r == nil || s.r.Plays(t))
}

// after is the next playable entry after i (repeat all wraps around), -1 at the end.
func (s *session) after(i int) int {
	n := len(s.queue)
	for step := 1; step <= n; step++ {
		j := i + step
		if j >= n {
			if s.repeat != "all" {
				return -1
			}
			j %= n
		}
		if s.playable(s.queue[j]) {
			return j
		}
	}
	return -1
}

// window: the uids the device should hold after the current one.
func (s *session) window() []string {
	ahead := s.r.Ahead()
	if s.repeat == "one" || ahead == 0 {
		return nil // the device repeats the entry itself / gets one entry at a time
	}
	var w []string
	var plays time.Duration
	for j := s.cur; len(w) < ahead && plays < windowPlays; {
		if j = s.after(j); j < 0 {
			break
		}
		w = append(w, s.queue[j].UID)
		plays += time.Duration(s.tracks[s.queue[j].TrackID].DurationMs) * time.Millisecond
	}
	return w
}

// held is what the device has after the current entry.
func (s *session) held() []Item {
	if s.at+1 >= len(s.handed) {
		return nil
	}
	return s.handed[s.at+1:]
}

// curKey is the entry the device is on, "" = nothing handed over.
func (s *session) curKey() string {
	if s.at < len(s.handed) {
		return s.handed[s.at].Key
	}
	return ""
}

// stale: the link of an entry handed over earlier will not work (much longer): it runs out, or
// pafs has another address since. Items from before a restart have no URL here, their age counts.
func (s *session) stale(it Item) bool {
	return !it.Made.IsZero() && time.Since(it.Made) > maxLinkAge || it.URL != "" && !strings.HasPrefix(it.URL, s.base+"/")
}

// inLine: the device holds the right entries, and enough of them.
func (s *session) inLine(w []string) bool {
	held := s.held()
	if len(held) > len(w) {
		return false
	}
	for i, it := range held {
		if it.UID != w[i] || s.stale(it) {
			return false
		}
	}
	return len(held) == len(w) || len(held) >= (s.r.Ahead()+1)/2
}

// checkNext has the entries after the current one brought in line, if they are not.
func (s *session) checkNext(done waits) {
	if s.r != nil && s.load == nil && s.flight == nil && s.next == nil && s.inLine(s.window()) {
		done.finish(nil)
		return
	}
	if s.next == nil {
		s.next = &nextOp{}
	}
	s.next.tries, s.next.after = 0, time.Time{}
	s.next.done = append(s.next.done, done...)
	s.wake()
}

func (s *session) curEntry() Entry {
	if s.cur >= 0 && s.cur < len(s.queue) {
		return s.queue[s.cur]
	}
	return Entry{}
}

func (s *session) item(ctx context.Context, uid string) (Item, error) {
	i, ok := s.pos[uid]
	if !ok {
		return Item{}, ErrNoEntry
	}
	t := s.tracks[s.queue[i].TrackID]
	path, err := s.m.lib.StreamPath(ctx, t.ID, s.user.ID)
	if err != nil {
		return Item{}, err
	}
	s.n++
	key := uid + "." + strconv.Itoa(s.n)
	ct := "audio/mpeg"
	if t.Format == "flac" {
		ct = "audio/flac"
	}
	image := s.base + "/icons/icon-512.png" // a release without a known cover
	if t.CoverID != 0 {
		cp, err := s.m.lib.CoverPath(ctx, t.CoverID, s.user.ID)
		if err != nil {
			return Item{}, err
		}
		image = s.base + cp
	}
	return Item{
		UID: uid, Key: key, URL: s.base + path + "&q=" + url.QueryEscape(key), ContentType: ct, Made: time.Now(),
		Title: t.Title, Artist: t.Artist, Album: t.Album, Image: image, DurationMs: t.DurationMs,
	}, nil
}

func (s *session) items(uids []string) ([]Item, error) {
	ctx, cancel := opCtx()
	defer cancel()
	out := make([]Item, 0, len(uids))
	for _, u := range uids {
		it, err := s.item(ctx, u)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, nil
}

// want has entry i loaded. It replaces whatever else was to be done.
func (s *session) want(i int, posMs int64, play bool, done waits) {
	if s.load != nil {
		s.load.done.finish(nil)
	}
	s.clearOps(nil)
	s.cur = i
	s.load = &loadOp{posMs: posMs, play: play, done: done}
	s.state, s.posMs, s.posAt, s.stuck = "loading", posMs, time.Now(), ""
	s.durMs = s.tracks[s.queue[i].TrackID].DurationMs
	s.saveState = true
	if f := s.flight; f != nil && f.cancel != nil {
		// one more load while the device is at the last one: it may finish, but not for long
		grace := loadGrace
		if s.dev.Kind == "upnp" {
			grace = loadGraceUPnP
		}
		time.AfterFunc(max(grace-time.Since(f.start), 0), f.cancel)
	}
	s.wake()
}

func (s *session) clearOps(err error) {
	if s.next != nil {
		s.next.done.finish(err)
	}
	if s.play != nil {
		s.play.done.finish(err)
	}
	if s.seek != nil {
		s.seek.done.finish(err)
	}
	s.next, s.play, s.seek = nil, nil, nil
}

// goOn loads the entry after the current one, or rests at the end of the queue.
func (s *session) goOn() {
	j := s.after(s.cur)
	if s.repeat == "one" && s.failed != s.curKey() {
		j = s.cur
	}
	if j < 0 || j >= len(s.queue) {
		s.state, s.stuck = "idle", ""
		return
	}
	s.want(j, 0, true, nil)
}

// goOnLater loads the next entry when the device does not move on from key by itself.
func (s *session) goOnLater(key string, d time.Duration) {
	s.stuck = key
	time.AfterFunc(d, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ended || s.r == nil || s.load != nil || s.stuck != key || s.curKey() != key {
			return
		}
		s.goOn()
		s.publish()
	})
}

// ---------- the worker ----------

func (s *session) work() {
	if s.restored && !s.loadTracks() {
		return
	}
	backoff := reconnectWait
	for {
		s.mu.Lock()
		connected, ended := s.r != nil, s.ended
		s.mu.Unlock()
		switch {
		case ended:
			return
		case !connected:
			if s.connect() {
				backoff = reconnectWait
				continue
			}
			select {
			case <-s.quit:
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, reconnectMax)
		case s.step():
		default:
			select {
			case <-s.quit:
				return
			case <-s.kick:
			}
		}
	}
}

// step does the most urgent piece of work; false when there is none.
func (s *session) step() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.ended || s.r == nil:
		return !s.ended
	case s.load != nil:
		s.doLoad()
	case s.seek != nil:
		op := s.seek
		err := s.unlocked(func(ctx context.Context, r Renderer) error { return r.Seek(ctx, op.posMs) })
		if s.seek == op {
			s.seek = nil
		}
		s.commandDone("seek", op.done, err)
	case s.play != nil:
		op := s.play
		err := s.unlocked(func(ctx context.Context, r Renderer) error {
			if op.on {
				return r.Play(ctx)
			}
			return r.Pause(ctx)
		})
		if s.play == op {
			s.play = nil
		}
		if errors.Is(err, errNoMedia) && op.on && s.load == nil && !s.ended {
			s.want(s.cur, s.position(), true, op.done) // the device forgot it
			return true
		}
		s.commandDone("play", op.done, err)
	case s.next != nil && time.Now().After(s.next.after):
		s.doNext()
	default:
		return false
	}
	return true
}

// unlocked runs a command without s.mu.
func (s *session) unlocked(fn func(context.Context, Renderer) error) error {
	r := s.r
	s.mu.Unlock()
	ctx, cancel := opCtx()
	err := fn(ctx, r)
	cancel()
	s.mu.Lock()
	return err
}

func (s *session) commandDone(what string, done waits, err error) {
	if err != nil && !s.ended {
		slog.Warn("cast: command failed", "device", s.dev.Name, "command", what, "err", err)
		if errors.Is(err, errLost) {
			s.lose(err.Error())
		} else if s.r != nil {
			r := s.r
			go r.Poll(context.Background()) // show what the device really does
		}
	}
	done.finish(err)
}

func (s *session) doLoad() {
	op := s.load
	s.load, s.flight = nil, op
	defer func() { s.flight = nil }()
	i := s.cur
	if !s.playable(s.queue[i]) {
		j := s.after(i)
		if j < 0 || j == i {
			s.failLoad(op, ErrNoPlayable)
			return
		}
		s.notice = fmt.Sprintf("not playable on %s: %s", s.dev.Name, s.tracks[s.queue[i].TrackID].Title)
		s.cur, op.posMs = j, 0
		s.posMs, s.durMs = 0, s.tracks[s.queue[j].TrackID].DurationMs
		s.publish()
	}
	uids := append([]string{s.curEntry().UID}, s.window()...)
	items, err := s.items(uids)
	if err != nil {
		s.failLoad(op, err)
		return
	}
	s.handed, s.at, s.sending, s.failed, s.counted, s.listened = items, 0, nil, "", "", 0
	s.saveState = true
	key, r, repeatOne := items[0].Key, s.r, s.repeat == "one"
	ctx, cancel := context.WithCancel(context.Background())
	op.start, op.cancel = time.Now(), cancel
	s.mu.Unlock()
	err = r.Load(ctx, items, op.posMs, op.play, repeatOne)
	cancel()
	s.mu.Lock()
	took := time.Since(op.start).Round(time.Millisecond)
	switch {
	case s.ended:
		op.done.finish(errEnded)
	case s.load != nil: // overtaken
		op.done.finish(nil)
		if errors.Is(err, errLost) && s.r == r {
			s.lose(err.Error())
		}
	case err == nil || (s.curKey() == key && s.state != "loading" && s.state != "idle"):
		if took > replyTimeout {
			slog.Info("cast: the device took long to start", "device", s.dev.Name, "took", took)
		}
		s.started = true
		if s.repeatOneChanged(repeatOne) {
			s.want(s.cur, s.position(), op.play, op.done)
			return
		}
		op.done.finish(nil)
		if s.r != nil && s.next == nil && !s.inLine(s.window()) {
			s.next = &nextOp{}
		}
	case errors.Is(err, errLost):
		// once more over a new connection, from where it was to start
		op.posMs = s.position()
		if op.tries++; op.tries > 3 {
			s.failLoad(op, err)
			return
		}
		s.load = op
		if s.r == r {
			s.lose(err.Error())
		}
	default:
		slog.Warn("cast: loading failed", "device", s.dev.Name, "track", s.curEntry().TrackID, "took", took, "err", err)
		var te trackError
		if errors.As(err, &te) && (s.after(s.cur) >= 0 || s.started) {
			s.trackFailed(key)
			s.publish()
			op.done.finish(nil)
			return
		}
		s.failLoad(op, err)
	}
}

func (s *session) repeatOneChanged(was bool) bool { return was != (s.repeat == "one") }

// failLoad: nothing plays. A session that never played ends.
func (s *session) failLoad(op *loadOp, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("the device does not answer")
	}
	s.state, s.errMsg = "idle", err.Error()
	if !s.started {
		if r := s.r; r != nil {
			s.r = nil
			go stopAndClose(r) // it may start after all
		}
		s.endLocked(err.Error())
	} else {
		if errors.Is(err, ErrNoPlayable) {
			s.handed, s.at = nil, 0
			s.stopPlaying() // the old entry is not in the queue any more
		}
		s.publish()
	}
	op.done.finish(err)
}

func stopAndClose(r Renderer) {
	ctx, cancel := opCtx()
	defer cancel()
	r.Stop(ctx)
	r.Close()
}

// doNext brings the entries after the current one on the device in line with the queue.
func (s *session) doNext() {
	op, w, held := s.next, s.window(), s.held()
	key := s.curKey()
	if key == "" || s.inLine(w) {
		s.next = nil
		op.done.finish(nil)
		return
	}
	// what stays keeps its key; without a URL it is from before a restart
	k := 0
	for k < len(held) && k < len(w) && held[k].UID == w[k] && held[k].URL != "" && !s.stale(held[k]) {
		k++
	}
	add, err := s.items(w[k:])
	r := s.r
	if err == nil {
		next := append(slices.Clone(held[:k]), add...)
		sending := append([]Item{s.handed[s.at]}, next...)
		s.sending = sending
		s.next = nil // a change of the queue from now on needs another round
		s.mu.Unlock()
		ctx, cancel := opCtx()
		err = r.SetNext(ctx, key, next)
		cancel()
		s.mu.Lock()
		s.sending = nil
		if errors.Is(err, errLost) { // it may have taken them or not: know them all
			sending = append(slices.Clone(s.handed[s.at:]), add...)
		}
		if (err == nil || errors.Is(err, errLost)) && !s.ended && s.load == nil {
			if i := slices.IndexFunc(sending, func(it Item) bool { return it.Key == s.curKey() }); i >= 0 {
				s.handed, s.at, s.saveState = sending, i, true
			}
		}
	}
	switch {
	case s.ended || s.load != nil:
		op.done.finish(nil)
		return
	case s.next != nil: // changed meanwhile
		s.next.done = append(s.next.done, op.done...)
		return
	case err == nil:
		op.done.finish(nil)
		if s.r != nil && !s.inLine(s.window()) {
			s.next = &nextOp{after: time.Now().Add(syncRetry)}
			s.later(syncRetry + 10*time.Millisecond)
		}
		return
	}
	s.next = op
	if errors.Is(err, errLost) {
		if s.r == r {
			s.lose(err.Error())
		}
		return
	}
	if errors.Is(err, errMoved) {
		go r.Poll(context.Background()) // the status that says so may have been lost
	} else {
		op.tries++
		slog.Warn("cast: updating the device queue", "device", s.dev.Name, "try", op.tries, "err", err)
	}
	if op.tries >= maxSyncs || errors.Is(err, errNoMedia) {
		// it does not take the change: load the current entry anew where it is
		done := op.done
		op.done = nil
		s.want(s.cur, s.position(), s.active(), done)
		return
	}
	d := time.Duration(max(op.tries, 1)) * syncRetry
	op.after = time.Now().Add(d)
	s.later(d + 10*time.Millisecond)
}

// ---------- connection ----------

// lose: the connection broke. The device plays on with what it holds; work connects again.
func (s *session) lose(why string) {
	r := s.r
	if r == nil || s.ended {
		return
	}
	slog.Warn("cast: connection lost, connecting again", "device", s.dev.Name, "err", why)
	s.r, s.lostAt = nil, time.Now()
	go r.Close()
	s.publish()
	s.wake()
}

// connect dials the device and picks up what it plays. False: try again later (or ended).
func (s *session) connect() bool {
	dev := s.m.current(s.dev)
	ctx, cancel := context.WithTimeout(context.Background(), deviceDialTTL)
	r, err := s.m.dial(ctx, dev)
	cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		if err == nil {
			r.Close()
		}
		return false
	}
	if err != nil {
		if !s.started && !s.restored {
			err = fmt.Errorf("%s not reachable: %w", s.dev.Name, err)
			slog.Warn("cast: starting failed", "device", s.dev.Name, "err", err)
			op := s.load
			s.load = nil
			s.endLocked(err.Error())
			if op != nil {
				op.done.finish(err)
			}
			return false
		}
		return s.notYet(err)
	}
	s.dev = dev
	s.r, s.base = r, s.m.baseURL(r)
	go s.listen(r)
	if s.load == nil && len(s.handed) > 0 {
		items, at := s.handed, s.at
		s.mu.Unlock()
		ctx, cancel := opCtx()
		err = r.Rejoin(ctx, items, at)
		cancel()
		s.mu.Lock()
		var gone goneError
		switch {
		case s.ended:
			return false
		case s.load != nil: // a new entry was chosen meanwhile
		case errors.As(err, &gone) && gone.idle && s.playedOut():
			s.goOn()
		case errors.As(err, &gone):
			s.endLocked(gone.msg)
			return false
		case err != nil:
			if s.r == r {
				s.r = nil
				go r.Close()
			}
			return s.notYet(err)
		}
	}
	if s.r != r {
		return false // lost again already
	}
	if !s.lostAt.IsZero() {
		slog.Info("cast: connected again", "device", s.dev.Name, "after", time.Since(s.lostAt).Round(time.Second))
	} else {
		slog.Info("cast: connected", "device", s.dev.Name, "kind", s.dev.Kind)
	}
	if s.restored {
		s.started = true
	}
	s.lostAt = time.Time{}
	if s.load == nil && len(s.handed) > 0 {
		s.checkNext(nil)
	}
	s.publish()
	return true
}

func (s *session) notYet(err error) bool {
	if time.Since(s.lostAt) > reconnectFor {
		s.endLocked("connection to the device lost")
		return false
	}
	slog.Debug("cast: not connected yet", "device", s.dev.Name, "err", err)
	return false
}

// playedOut: by now the device must have come to the end of what it held (and is idle for that).
func (s *session) playedOut() bool {
	if s.state != "playing" && s.state != "buffering" {
		return false
	}
	left := s.durMs - s.posMs - time.Since(s.posAt).Milliseconds()
	for _, it := range s.held() {
		left += it.DurationMs
	}
	if left > 5000 {
		return false
	}
	if n := len(s.handed); n > 0 { // on from the last entry it had
		if j, ok := s.pos[s.handed[n-1].UID]; ok {
			s.cur, s.at = j, n-1
		}
	}
	return true
}

// ---------- device events ----------

func (s *session) handle(r Renderer, ev Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || s.r != r {
		return
	}
	if ev.Gone {
		s.endLocked(ev.Err)
		return
	}
	if ev.Lost {
		s.lose(ev.Err)
		return
	}
	if ev.HasVolume {
		s.volume, s.muted = ev.Volume, ev.Muted
	}
	if s.load != nil || s.curKey() == "" || !s.follow(ev.Key) || s.load != nil {
		// about an entry that is on its way out: only the volume counts
		if ev.HasVolume {
			s.publish()
		}
		return
	}
	if ev.HasPosition && s.seek == nil {
		// repeat one: the same entry started over
		if s.posMs > 10000 && ev.PositionMs < s.posMs-5000 && ev.PositionMs < 5000 && s.state == "playing" {
			s.listened, s.counted = 0, ""
		}
		s.posMs, s.posAt = ev.PositionMs, time.Now()
	}
	if ev.DurationMs > 0 {
		s.durMs = ev.DurationMs
	}
	was := s.state
	switch ev.State {
	case "PLAYING":
		s.started, s.stuck = true, ""
		s.errors, s.errMsg = 0, ""
		if s.play == nil || s.play.on { // not while a pause is on its way
			s.state = "playing"
		}
	case "PAUSED":
		s.stuck = ""
		if s.play == nil || !s.play.on {
			s.state = "paused"
		}
	case "BUFFERING":
		if s.play == nil || s.play.on {
			s.state = "buffering"
		}
	case "IDLE":
		s.idle(ev)
	}
	if s.state != was {
		s.saveState = true
	}
	s.publish()
}

// follow moves the session to the entry key the device is on; false when it is none of ours.
func (s *session) follow(key string) bool {
	if key == "" || key == s.curKey() {
		return true
	}
	find := func(list []Item) int {
		return slices.IndexFunc(list, func(it Item) bool { return it.Key == key })
	}
	if i := find(s.handed); i >= 0 {
		s.at = i
	} else if i := find(s.sending); i >= 0 {
		s.handed, s.at = s.sending, i
	} else {
		return false
	}
	s.listened, s.counted, s.stuck, s.saveState = 0, "", "", true
	s.posMs, s.posAt = 0, time.Now()
	j, ok := s.pos[s.handed[s.at].UID]
	if !ok {
		// it was taken out of the queue just before the device came to it
		if s.goOn(); s.load == nil {
			s.stopPlaying()
		}
		s.publish()
		return false
	}
	s.cur, s.durMs = j, s.tracks[s.queue[j].TrackID].DurationMs
	if s.flight == nil && s.sending == nil && !s.inLine(s.window()) {
		s.checkNext(nil)
	}
	return true
}

func (s *session) stopPlaying() {
	s.play = &playOp{on: false}
	s.state = "idle"
	s.wake()
}

func (s *session) idle(ev Event) {
	key, more := s.curKey(), len(s.held()) > 0 && !ev.Empty
	switch ev.IdleReason {
	case "INTERRUPTED": // replaced by our own load
	case "":
		if s.state != "loading" && s.stuck == "" {
			s.state = "idle"
		}
	case "ERROR":
		s.trackFailed(key)
	case "FINISHED":
		if more {
			// it goes on with what it holds, else load it
			if s.stuck != key {
				s.state = "buffering"
				s.goOnLater(key, deviceMovesOn)
			}
			return
		}
		s.posMs = 0
		s.goOn()
	default: // CANCELLED: stopped on the device
		s.state = "idle"
	}
}

// trackFailed moves on after a track failed (file moved, share offline, format not supported).
func (s *session) trackFailed(key string) {
	if key == "" || key != s.curKey() || s.failed == key {
		return
	}
	s.failed = key
	s.errors++
	slog.Warn("cast: track failed", "device", s.dev.Name, "track", s.curEntry().TrackID, "in a row", s.errors)
	if s.errors > maxErrors {
		s.state, s.errMsg = "idle", "too many tracks failed in a row"
		return
	}
	s.errMsg = "track not playable, skipped"
	if s.after(s.cur) < 0 {
		s.state = "idle"
		return
	}
	s.state = "buffering"
	d := errorSkipWait
	if len(s.held()) > 0 {
		d = deviceSkips
	}
	s.goOnLater(key, d)
}

// tick counts listening time for the history: 30 s of real playback (half of a short track).
func (s *session) tick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	defer func() { s.lastTick = now }()
	if s.ended || s.r == nil || s.load != nil || s.state != "playing" {
		return
	}
	if d := now.Sub(s.lastTick); d > 0 && d < 3*time.Second {
		s.listened += d
	}
	need := 30 * time.Second
	if half := time.Duration(s.durMs) * time.Millisecond / 2; half > 0 && half < need {
		need = half
	}
	if e, key := s.curEntry(), s.curKey(); key != "" && s.counted != key && s.listened >= need {
		s.counted, s.saveState = key, true
		uid, track := s.user.ID, e.TrackID
		go func() {
			ctx, cancel := opCtx()
			defer cancel()
			s.m.lib.RecordPlay(ctx, uid, track)
		}()
	}
}

// ---------- commands from the browser ----------

func (s *session) active() bool {
	return s.state == "playing" || s.state == "buffering" || s.state == "loading"
}

// newer takes note of a numbered request; false when a newer one of the same tab about the same
// thing (mark) was already taken.
func (s *session) newer(from Sender, mark *int64) bool {
	if from.Client == "" || from.Seq <= 0 {
		return true
	}
	if s.client != from.Client {
		s.client, s.seq, s.seqQueue, s.seqEntry, s.seqPlay, s.seqAt = from.Client, 0, 0, 0, 0, 0
	}
	if *mark >= from.Seq {
		return false
	}
	*mark = from.Seq
	s.seq = max(s.seq, from.Seq)
	return true
}

func (s *session) busyFor(u User, takeover bool) error {
	if s.user.ID != 0 && s.user.ID != u.ID && s.active() && !takeover {
		return BusyError{Username: s.user.Name}
	}
	return nil
}

func (s *session) setQueue(ctx context.Context, u User, q Queue) (<-chan error, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return nil, errEnded
	}
	if err := s.busyFor(u, q.Takeover); err != nil {
		return nil, err
	}
	var missing []int64
	for _, e := range q.Items {
		if _, ok := s.tracks[e.TrackID]; !ok {
			missing = append(missing, e.TrackID)
		}
	}
	if len(missing) > 0 {
		s.mu.Unlock()
		ctx, cancel := context.WithTimeout(ctx, opTimeout)
		found, err := s.m.lib.Tracks(ctx, missing)
		cancel()
		s.mu.Lock()
		if s.ended {
			return nil, errEnded
		}
		if err != nil {
			if s.user.ID == 0 {
				s.endLocked(err.Error())
			}
			return nil, err
		}
		if err := s.busyFor(u, q.Takeover); err != nil {
			return nil, err
		}
		for id, t := range found {
			s.tracks[id] = t
		}
	}
	if !s.newer(q.Sender, &s.seqQueue) {
		return nil, nil
	}
	if !s.newer(q.Sender, &s.seqEntry) { // the tab went to another entry since
		if uid := s.curEntry().UID; slices.ContainsFunc(q.Items, func(e Entry) bool { return e.UID == uid }) {
			q.Current = uid
		}
	}
	prevUID, fresh, flip := s.curEntry().UID, s.user.ID == 0, (s.repeat == "one") != (q.Repeat == "one")
	s.user, s.queue, s.repeat = u, q.Items, q.Repeat
	s.pos = make(map[string]int, len(q.Items))
	for i, e := range q.Items {
		s.pos[e.UID] = i
	}
	if len(s.tracks) > 2*len(q.Items)+200 { // what earlier queues left
		keep := make(map[int64]Track, len(q.Items))
		for _, e := range q.Items {
			if t, ok := s.tracks[e.TrackID]; ok {
				keep[e.TrackID] = t
			}
		}
		s.tracks = keep
	}
	s.cur = s.pos[q.Current]
	s.saveQueue, s.saveState = true, true
	done := make(chan error, 1)
	same := !fresh && prevUID == q.Current
	switch {
	case same && s.load != nil: // it is about to be loaded anyway, with the new queue
		s.load.done = append(s.load.done, done)
	case same && s.state == "idle" && !q.Playing: // nothing plays: the new queue counts from the next start
		done <- nil
	case same && s.state != "idle" && flip && s.flight == nil: // the device needs the new window and repeat mode
		s.want(s.cur, s.position(), s.active(), waits{done})
	case same && s.state != "idle":
		s.checkNext(waits{done}) // only the rest of the queue changed
	default:
		s.newer(q.Sender, &s.seqPlay)
		s.newer(q.Sender, &s.seqAt)
		s.want(s.cur, q.PositionMs, q.Playing, waits{done})
	}
	s.publish()
	return done, nil
}

func (s *session) jump(u User, j Jump) (<-chan error, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.pos[j.UID]
	if s.ended {
		return nil, ErrNoSession
	}
	if !ok || s.user.ID != u.ID {
		return nil, ErrNoEntry
	}
	if !s.newer(j.Sender, &s.seqEntry) {
		return nil, nil
	}
	s.newer(j.Sender, &s.seqPlay)
	s.newer(j.Sender, &s.seqAt)
	done := make(chan error, 1)
	s.want(i, max(j.PositionMs, 0), j.Playing, waits{done})
	s.publish()
	return done, nil
}

func (s *session) control(c Command) (<-chan error, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return nil, ErrNoSession
	}
	done := make(chan error, 1)
	switch c.Action {
	case "play", "pause":
		if !s.newer(c.Sender, &s.seqPlay) {
			return nil, nil
		}
		on := c.Action == "play"
		old := s.curKey() == "" || s.stale(s.handed[s.at])
		switch {
		case len(s.queue) == 0:
			done <- nil
		case s.load != nil:
			s.load.play = on
			s.load.done = append(s.load.done, done)
		case on && s.flight == nil && (s.state == "idle" || old):
			s.want(s.cur, s.position(), true, waits{done})
		case s.state == "idle" && !on:
			done <- nil
		default:
			if s.play != nil {
				s.play.done.finish(nil)
			}
			s.play = &playOp{on: on, done: waits{done}}
			s.posMs, s.posAt = s.position(), time.Now()
			if on {
				s.state = "playing"
			} else {
				s.state = "paused"
			}
			s.wake()
		}
	case "seek":
		if !s.newer(c.Sender, &s.seqAt) {
			return nil, nil
		}
		pos := max(c.PositionMs, 0)
		switch {
		case len(s.queue) == 0:
			done <- nil
		case s.load != nil:
			s.load.posMs = pos
			s.load.done = append(s.load.done, done)
		case s.state == "idle" && s.flight == nil:
			s.want(s.cur, pos, false, waits{done})
		default:
			if s.seek != nil {
				s.seek.done.finish(nil)
			}
			s.seek = &seekOp{posMs: pos, done: waits{done}}
			s.wake()
		}
		s.posMs, s.posAt = pos, time.Now()
	case "volume":
		r := s.r
		if r == nil {
			return nil, errors.New("not connected to the device right now")
		}
		// only what is asked for: the other one may have been changed on the device just now
		var level *float64
		if c.Volume != nil {
			s.volume = min(max(*c.Volume, 0), 1)
			v := s.volume
			level = &v
		}
		if c.Muted != nil {
			s.muted = *c.Muted
		}
		go func() { // independent of what plays, so not in line with the rest
			ctx, cancel := opCtx()
			defer cancel()
			err := r.SetVolume(ctx, level, c.Muted)
			if errors.Is(err, errLost) {
				s.mu.Lock()
				if s.r == r {
					s.lose(err.Error())
				}
				s.mu.Unlock()
			}
			done <- err
		}()
	default:
		return nil, invalid("unknown action %q", c.Action)
	}
	s.saveState = true
	s.publish()
	return done, nil
}

func (s *session) stop() (Status, error) {
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return Status{}, ErrNoSession
	}
	st, r, dev, items, at := s.statusLocked(), s.r, s.dev, s.handed, s.at
	s.r = nil // endLocked would close it
	s.endLocked("")
	s.mu.Unlock()
	if r != nil {
		stopAndClose(r)
		return st, nil
	}
	if len(items) > 0 {
		go func() { // not connected right now, but the device may still play
			ctx, cancel := context.WithTimeout(context.Background(), deviceDialTTL)
			defer cancel()
			if r, err := s.m.dial(ctx, dev); err == nil {
				go func() {
					for range r.Events() {
					}
				}()
				if r.Rejoin(ctx, items, at) == nil {
					r.Stop(ctx)
				}
				r.Close()
			}
		}()
	}
	return st, nil
}

func (s *session) endLocked(msg string) {
	if s.ended {
		return
	}
	s.ended, s.state, s.errMsg = true, "ended", msg
	slog.Info("cast: ended", "device", s.dev.Name, "why", msg)
	close(s.quit)
	if s.flight != nil && s.flight.cancel != nil {
		s.flight.cancel()
	}
	if s.load != nil {
		s.load.done.finish(errEnded)
		s.load = nil
	}
	s.clearOps(errEnded)
	if s.r != nil {
		go s.r.Close()
	}
	s.m.remove(s)
	s.publish()
}

// ---------- status ----------

// position is where the device is now, moved on from the last report while playing.
func (s *session) position() int64 {
	p := s.posMs
	if s.state == "playing" {
		p += time.Since(s.posAt).Milliseconds()
	}
	if s.durMs > 0 {
		p = min(p, s.durMs)
	}
	return max(p, 0)
}

func (s *session) statusLocked() Status {
	e := s.curEntry()
	return Status{
		DeviceID: s.dev.ID, Device: s.dev.Name, UserID: s.user.ID, Username: s.user.Name,
		UID: e.UID, TrackID: e.TrackID, State: s.state, PositionMs: s.position(), DurationMs: s.durMs,
		Volume: s.volume, Muted: s.muted, Error: s.errMsg, Notice: s.notice,
		Connecting: !s.lostAt.IsZero() && !s.ended, Client: s.client, Seq: s.seq,
	}
}

func (s *session) publish() {
	st := s.statusLocked()
	s.notice = "" // a notice is shown once
	s.snapMu.Lock()
	s.snap, s.snapAt = st, time.Now()
	s.snap.Notice = ""
	s.snapMu.Unlock()
	if s.m.onStatus != nil {
		s.m.onStatus(st)
	}
}

func (s *session) snapshot() Status {
	s.snapMu.Lock()
	defer s.snapMu.Unlock()
	st := s.snap
	if st.State == "playing" { // move the position on to now (s.mu is not taken: lock order)
		st.PositionMs += time.Since(s.snapAt).Milliseconds()
		if st.DurationMs > 0 {
			st.PositionMs = min(st.PositionMs, st.DurationMs)
		}
	}
	return st
}

// ---------- over a restart of pafs ----------

type savedItem struct {
	Key        string    `json:"key"`
	UID        string    `json:"uid"`
	DurationMs int64     `json:"durationMs"`
	Made       time.Time `json:"made"`
}

type savedState struct {
	Name     string      `json:"name"`
	Model    string      `json:"model"`
	Kind     string      `json:"kind"`
	Addr     string      `json:"addr"`
	UserID   int64       `json:"userId"`
	User     string      `json:"user"`
	Repeat   string      `json:"repeat"`
	Cur      string      `json:"cur"`
	Handed   []savedItem `json:"handed"`
	At       int         `json:"at"`
	N        int         `json:"n"`
	State    string      `json:"state"`
	PosMs    int64       `json:"posMs"`
	PosAt    time.Time   `json:"posAt"`
	DurMs    int64       `json:"durMs"`
	Volume   float64     `json:"volume"`
	Muted    bool        `json:"muted"`
	Counted  string      `json:"counted"`
	Listened int64       `json:"listenedMs"`
}

// save writes what changed since the last time. The device is asked for its state again after a
// restart, so the position does not have to be saved all the time.
func (s *session) save() {
	s.m.saveMu.Lock()
	defer s.m.saveMu.Unlock()
	s.mu.Lock()
	if s.ended || !s.started || !s.saveState && !s.saveQueue || len(s.handed) == 0 || time.Now().Before(s.saveAfter) {
		s.mu.Unlock()
		return
	}
	st := savedState{
		Name: s.dev.Name, Model: s.dev.Model, Kind: s.dev.Kind, Addr: s.dev.addr, UserID: s.user.ID, User: s.user.Name, Repeat: s.repeat,
		Cur: s.curEntry().UID, At: s.at, N: s.n, State: s.state, PosMs: s.posMs, PosAt: s.posAt, DurMs: s.durMs,
		Volume: s.volume, Muted: s.muted, Counted: s.counted, Listened: s.listened.Milliseconds(),
	}
	for _, it := range s.handed {
		st.Handed = append(st.Handed, savedItem{Key: it.Key, UID: it.UID, DurationMs: it.DurationMs, Made: it.Made})
	}
	sv := SavedSession{DeviceID: s.dev.ID, SID: s.sid, UserID: s.user.ID}
	withQueue := s.saveQueue
	queue := s.queue // replaced as a whole, never changed
	s.saveQueue, s.saveState = false, false
	s.mu.Unlock()
	sv.State, _ = json.Marshal(st)
	if withQueue {
		sv.Queue, _ = json.Marshal(queue)
	}
	ctx, cancel := opCtx()
	defer cancel()
	err := s.m.lib.SaveSession(ctx, sv)
	if errors.Is(err, ErrNotSaved) { // its row is gone: write all of it
		withQueue = true
		sv.Queue, _ = json.Marshal(queue)
		err = s.m.lib.SaveSession(ctx, sv)
	}
	if err != nil {
		slog.Warn("cast: saving the session", "device", s.dev.Name, "err", err)
		s.mu.Lock()
		s.saveState, s.saveQueue, s.saveAfter = true, s.saveQueue || withQueue, time.Now().Add(saveRetry)
		s.mu.Unlock()
	}
}

func (s *session) drop() {
	s.m.saveMu.Lock()
	defer s.m.saveMu.Unlock()
	ctx, cancel := opCtx()
	defer cancel()
	if err := s.m.lib.DropSession(ctx, s.dev.ID, s.sid); err != nil {
		slog.Warn("cast: forgetting the session", "device", s.dev.Name, "err", err)
	}
}

func restoreSession(m *Manager, sv SavedSession) (*session, error) {
	var st savedState
	var queue []Entry
	if err := json.Unmarshal(sv.State, &st); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(sv.Queue, &queue); err != nil {
		return nil, err
	}
	s := newSession(m, Device{ID: sv.DeviceID, Name: st.Name, Model: st.Model, Kind: st.Kind, addr: st.Addr})
	s.sid, s.restored, s.lostAt = sv.SID, true, time.Now()
	s.user, s.queue, s.repeat = User{ID: st.UserID, Name: st.User}, queue, st.Repeat
	s.pos = make(map[string]int, len(queue))
	for i, e := range queue {
		s.pos[e.UID] = i
	}
	cur, ok := s.pos[st.Cur]
	if !ok || st.At < 0 || st.At >= len(st.Handed) {
		return nil, errors.New("incomplete")
	}
	for _, it := range st.Handed {
		s.handed = append(s.handed, Item{Key: it.Key, UID: it.UID, DurationMs: it.DurationMs, Made: it.Made})
	}
	s.cur, s.at, s.n = cur, st.At, st.N
	s.state, s.posMs, s.posAt, s.durMs = st.State, st.PosMs, st.PosAt, st.DurMs
	s.volume, s.muted, s.counted, s.listened = st.Volume, st.Muted, st.Counted, time.Duration(st.Listened)*time.Millisecond
	s.snap, s.snapAt = s.statusLocked(), time.Now()
	return s, nil
}

// loadTracks reads the track data of a restored queue; false when the session ended over it.
func (s *session) loadTracks() bool {
	for wait := reconnectWait; ; wait = min(wait*2, reconnectMax) {
		s.mu.Lock()
		ids := make([]int64, 0, len(s.queue))
		for _, e := range s.queue {
			ids = append(ids, e.TrackID)
		}
		ended, late := s.ended, time.Since(s.lostAt) > reconnectFor
		if !ended && late {
			s.endLocked("connection to the device lost")
		}
		s.mu.Unlock()
		if ended || late {
			return false
		}
		ctx, cancel := opCtx()
		found, err := s.m.lib.Tracks(ctx, ids)
		cancel()
		if err == nil {
			s.mu.Lock()
			for id, t := range found {
				s.tracks[id] = t
			}
			s.mu.Unlock()
			return true
		}
		slog.Warn("cast: reading the queue of a saved session", "device", s.dev.Name, "err", err)
		select {
		case <-s.quit:
			return false
		case <-time.After(wait):
		}
	}
}
