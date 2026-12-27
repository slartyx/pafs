package cast

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"plainaudiofs/internal/config"
)

func TestCastMessageRoundTrip(t *testing.T) {
	m := castMessage{source: senderID, dest: "web-5", namespace: nsMedia, payload: `{"type":"PLAY","x":"` + strings.Repeat("ü", 300) + `"}`}
	var buf bytes.Buffer
	if err := writeFrame(&buf, m); err != nil {
		t.Fatal(err)
	}
	got, err := readFrame(&buf)
	if err != nil || got != m {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := unmarshalCastMessage([]byte{0x32, 0x7f, 'a'}); err == nil {
		t.Error("truncated string accepted")
	}
}

func TestUIDOf(t *testing.T) {
	if u := uidOf("http://x:8080/api/stream/5?st=abc&q=m1-2-xyz.17"); u != "m1-2-xyz" {
		t.Fatalf("got %q", u)
	}
	if u := uidOf("http://x/other"); u != "" {
		t.Fatalf("got %q", u)
	}
}

func TestMDNSParse(t *testing.T) {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{Response: true, Authoritative: true})
	b.StartAnswers()
	svc := dnsmessage.MustNewName(castService)
	inst := dnsmessage.MustNewName("Google-Nest-Mini-abc123._googlecast._tcp.local.")
	host := dnsmessage.MustNewName("abc123.local.")
	rh := func(n dnsmessage.Name) dnsmessage.ResourceHeader {
		return dnsmessage.ResourceHeader{Name: n, Class: dnsmessage.ClassINET, TTL: 120}
	}
	b.PTRResource(rh(svc), dnsmessage.PTRResource{PTR: inst})
	b.StartAdditionals()
	b.SRVResource(rh(inst), dnsmessage.SRVResource{Port: 8009, Target: host})
	b.TXTResource(rh(inst), dnsmessage.TXTResource{TXT: []string{"id=abc123", "md=Google Nest Mini", "fn=Küche"}})
	b.AResource(rh(host), dnsmessage.AResource{A: [4]byte{192, 168, 1, 51}})
	// a speaker group: no A record, the answer's source address is used
	b2 := dnsmessage.NewBuilder(nil, dnsmessage.Header{Response: true})
	b2.StartAnswers()
	grp := dnsmessage.MustNewName("Google-Cast-Group-def._googlecast._tcp.local.")
	b2.PTRResource(rh(svc), dnsmessage.PTRResource{PTR: grp})
	b2.SRVResource(rh(grp), dnsmessage.SRVResource{Port: 32187, Target: dnsmessage.MustNewName("def.local.")})
	b2.TXTResource(rh(grp), dnsmessage.TXTResource{TXT: []string{"id=def", "md=Google Cast Group", "fn=Erdgeschoss"}})
	p1, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	p2, err := b2.Finish()
	if err != nil {
		t.Fatal(err)
	}
	r := newMDNSResult()
	r.add(p1, net.IPv4(192, 168, 1, 51))
	r.add(p2, net.IPv4(192, 168, 1, 60))
	r.add([]byte{1, 2, 3}, nil) // garbage is ignored
	got := r.devices()
	want := []Device{
		{ID: "abc123", Name: "Küche", Model: "Google Nest Mini", Kind: "cast", addr: "192.168.1.51:8009"},
		{ID: "def", Name: "Erdgeschoss", Model: "Google Cast Group", Kind: "cast-group", addr: "192.168.1.60:32187"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestWindow(t *testing.T) {
	s := &session{r: &chromecast{}, tracks: map[int64]Track{
		1: {ID: 1, Format: "mp3"}, 2: {ID: 2, Format: "flac", SampleRate: 192000}, 3: {ID: 3, Format: "flac", SampleRate: 44100},
	}}
	s.queue = []Entry{{"a", 1}, {"b", 2}, {"c", 3}, {"d", 9}} // b: 192 kHz, d: unknown track
	s.repeat = "off"
	if w := s.window(); !slices.Equal(w, []string{"c"}) {
		t.Fatalf("off: %v", w)
	}
	s.repeat = "all"
	if w := s.window(); len(w) != castWindow || !slices.Equal(w[:3], []string{"c", "a", "c"}) {
		t.Fatalf("all: %v", w)
	}
	s.cur = 2
	if w := s.window(); !slices.Equal(w[:2], []string{"a", "c"}) {
		t.Fatalf("all from c: %v", w)
	}
	// the links are valid for a day: not too much ahead
	s.tracks[1] = Track{ID: 1, Format: "mp3", DurationMs: 3 * 3600 * 1000}
	if w := s.window(); !slices.Equal(w, []string{"a", "c", "a", "c", "a"}) {
		t.Fatalf("long tracks: %v", w)
	}
	s.repeat = "one"
	if w := s.window(); w != nil {
		t.Fatalf("one: %v", w)
	}
}

// ---------- a fake Cast device ----------

type fakeItem struct {
	id        int
	contentID string
	image     string // the first image of the metadata
}

type fakeMessage struct {
	conn net.Conn
	msg  castMessage
}

type fakeDevice struct {
	t  *testing.T
	ln net.Listener

	wmu  sync.Mutex
	conn net.Conn
	out  chan fakeMessage // one writer: the messages arrive in the order they were sent

	mu       sync.Mutex
	launched bool
	items    []fakeItem
	nextID   int
	current  int
	state    string
	reason   string
	volume   float64
	volumes  []string // the volume messages
	got      []string
	media    int // mediaSessionId, counts the loads

	// what goes wrong
	loadDelay time.Duration  // the answer to a load takes this long
	mute      string         // commands of this type get no answer
	refuse    map[string]int // commands of this type are refused so many times
	terse     bool           // its statuses do not say which item it is on
}

func selfSigned(t *testing.T) tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func newFakeDevice(t *testing.T) *fakeDevice {
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDevice{t: t, ln: ln, volume: 0.5, state: "IDLE", refuse: map[string]int{}, out: make(chan fakeMessage, 1024)}
	done := make(chan struct{})
	t.Cleanup(func() { ln.Close(); close(done) })
	go f.serve()
	go func() {
		for {
			select {
			case m := <-f.out:
				writeFrame(m.conn, m.msg)
			case <-done:
				return
			}
		}
	}()
	return f
}

func (f *fakeDevice) serve() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.wmu.Lock()
		f.conn = c
		f.wmu.Unlock()
		for {
			m, err := readFrame(c)
			if err != nil {
				break
			}
			f.handle(m)
		}
		c.Close()
	}
}

// send never waits for the network, so f.mu may be held: a status is sent before the state changes again.
func (f *fakeDevice) send(ns, src string, v map[string]any) {
	b, _ := json.Marshal(v)
	f.wmu.Lock()
	defer f.wmu.Unlock()
	if f.conn != nil {
		f.out <- fakeMessage{f.conn, castMessage{source: src, dest: senderID, namespace: ns, payload: string(b)}}
	}
}

func (f *fakeDevice) receiverStatus(reqID any) map[string]any {
	apps := []map[string]any{}
	if f.launched {
		apps = append(apps, map[string]any{"appId": defaultMediaReceiver, "displayName": "Default Media Receiver", "sessionId": "sess-1", "transportId": "web-1"})
	}
	return map[string]any{"type": "RECEIVER_STATUS", "requestId": reqID, "status": map[string]any{
		"applications": apps, "volume": map[string]any{"level": f.volume, "muted": false},
	}}
}

func (f *fakeDevice) mediaStatus(reqID any) map[string]any {
	st := map[string]any{"mediaSessionId": f.media, "playerState": f.state, "currentTime": 12.5}
	if f.reason != "" {
		st["idleReason"] = f.reason
	}
	if f.current < len(f.items) {
		it := f.items[f.current]
		if !f.terse {
			st["currentItemId"] = it.id
		}
		st["media"] = map[string]any{"contentId": it.contentID, "duration": 200.0}
	}
	list := []any{st}
	if f.media == 0 {
		list = []any{}
	}
	return map[string]any{"type": "MEDIA_STATUS", "requestId": reqID, "status": list}
}

func (f *fakeDevice) handle(m castMessage) {
	var p map[string]any
	json.Unmarshal([]byte(m.payload), &p)
	typ, _ := p["type"].(string)
	id := p["requestId"]
	f.mu.Lock()
	defer f.mu.Unlock()
	if m.namespace != nsHeartbeat && m.namespace != nsConnection {
		f.got = append(f.got, typ)
	}
	addItems := func(list []any) {
		for _, x := range list {
			f.nextID++
			media := x.(map[string]any)["media"].(map[string]any)
			img := ""
			if meta, ok := media["metadata"].(map[string]any); ok {
				if imgs, ok := meta["images"].([]any); ok && len(imgs) > 0 {
					img, _ = imgs[0].(map[string]any)["url"].(string)
				}
			}
			f.items = append(f.items, fakeItem{id: f.nextID, contentID: media["contentId"].(string), image: img})
		}
	}
	switch m.namespace {
	case nsHeartbeat:
		if typ == "PING" {
			f.send(nsHeartbeat, receiverID, map[string]any{"type": "PONG"})
		}
	case nsReceiver:
		switch typ {
		case "LAUNCH":
			f.launched = true
		case "STOP":
			f.launched = false
		case "SET_VOLUME":
			if v, ok := p["volume"].(map[string]any)["level"].(float64); ok {
				f.volume = v
			}
			b, _ := json.Marshal(p["volume"])
			f.volumes = append(f.volumes, string(b))
		}
		f.send(nsReceiver, receiverID, f.receiverStatus(id))
	case nsMedia:
		if f.refuse[typ] > 0 {
			f.refuse[typ]--
			f.send(nsMedia, "web-1", map[string]any{"type": "INVALID_REQUEST", "requestId": id, "reason": "REFUSED"})
			return
		}
		switch typ {
		case "QUEUE_LOAD":
			f.media++
			f.items, f.current, f.reason = nil, 0, ""
			list := p["items"].([]any)
			addItems(list)
			f.state = "PLAYING"
			if auto, ok := list[0].(map[string]any)["autoplay"].(bool); ok && !auto {
				f.state = "PAUSED"
			}
		case "QUEUE_INSERT":
			addItems(p["items"].([]any))
		case "QUEUE_REMOVE":
			cur := f.items[f.current].id
			for _, x := range p["itemIds"].([]any) {
				f.items = slices.DeleteFunc(f.items, func(it fakeItem) bool { return it.id == int(x.(float64)) })
			}
			f.current = slices.IndexFunc(f.items, func(it fakeItem) bool { return it.id == cur })
		case "QUEUE_GET_ITEM_IDS":
			ids := []int{}
			for _, it := range f.items {
				ids = append(ids, it.id)
			}
			f.send(nsMedia, "web-1", map[string]any{"type": "QUEUE_ITEM_IDS", "requestId": id, "itemIds": ids})
			return
		case "QUEUE_GET_ITEMS":
			list := []any{}
			for _, it := range f.items {
				list = append(list, map[string]any{"itemId": it.id, "media": map[string]any{"contentId": it.contentID}})
			}
			f.send(nsMedia, "web-1", map[string]any{"type": "QUEUE_ITEMS", "requestId": id, "items": list})
			return
		case "PAUSE":
			f.state = "PAUSED"
		case "PLAY":
			f.state = "PLAYING"
		}
		if typ == f.mute { // it does what it is told, but the answer is lost
			f.send(nsMedia, "web-1", f.mediaStatus(0))
			return
		}
		st := f.mediaStatus(id)
		if typ == "QUEUE_LOAD" && f.loadDelay > 0 {
			time.AfterFunc(f.loadDelay, func() { f.send(nsMedia, "web-1", st) })
			return
		}
		f.send(nsMedia, "web-1", st)
	}
}

// drop cuts the control connection; the device plays on.
func (f *fakeDevice) drop() {
	f.wmu.Lock()
	defer f.wmu.Unlock()
	f.conn.Close()
}

func (f *fakeDevice) count(typ string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, g := range f.got {
		if g == typ {
			n++
		}
	}
	return n
}

// playing is the entry the device is on.
func (f *fakeDevice) playing() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current < 0 || f.current >= len(f.items) {
		return ""
	}
	return uidOf(f.items[f.current].contentID)
}

// finish: the current item ended, the device moves on (or stops at the end of its queue).
func (f *fakeDevice) finish() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current+1 < len(f.items) {
		f.current++
	} else {
		f.state, f.reason = "IDLE", "FINISHED"
	}
	f.send(nsMedia, "web-1", f.mediaStatus(0))
}

func (f *fakeDevice) queue() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, it := range f.items {
		out = append(out, uidOf(it.contentID))
	}
	return out
}

func (f *fakeDevice) received(typ string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.got, typ)
}

// ---------- manager against the fake device ----------

type fakeLib struct {
	mu    sync.Mutex
	plays []int64
	saved map[string]SavedSession
}

func (l *fakeLib) SaveSession(ctx context.Context, s SavedSession) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.saved == nil {
		l.saved = map[string]SavedSession{}
	}
	if s.Queue == nil {
		if l.saved[s.DeviceID].SID != s.SID {
			return ErrNotSaved
		}
		s.Queue = l.saved[s.DeviceID].Queue
	}
	l.saved[s.DeviceID] = s
	return nil
}

func (l *fakeLib) DropSession(ctx context.Context, deviceID, sid string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.saved[deviceID].SID == sid {
		delete(l.saved, deviceID)
	}
	return nil
}

func (l *fakeLib) SavedSessions(ctx context.Context) ([]SavedSession, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []SavedSession
	for _, s := range l.saved {
		out = append(out, s)
	}
	return out, nil
}

func (l *fakeLib) Tracks(ctx context.Context, ids []int64) (map[int64]Track, error) {
	out := map[int64]Track{}
	for _, id := range ids {
		t := Track{ID: id, Title: fmt.Sprintf("track %d", id), Artist: "artist", Album: "release", DurationMs: 200000, Format: "mp3"}
		if id == 3 {
			t.Format, t.SampleRate = "flac", 192000
		}
		if id%2 == 0 { // even tracks are on a release with a cover
			t.CoverID = 100 + id
		}
		out[id] = t
	}
	return out, nil
}

func (l *fakeLib) StreamPath(ctx context.Context, trackID, userID int64) (string, error) {
	return fmt.Sprintf("/api/stream/%d?st=tok-%d", trackID, userID), nil
}

func (l *fakeLib) CoverPath(ctx context.Context, folderID, userID int64) (string, error) {
	return fmt.Sprintf("/api/folders/%d/cover?st=ctok-%d", folderID, userID), nil
}

func (l *fakeLib) RecordPlay(ctx context.Context, userID, trackID int64) {
	l.mu.Lock()
	l.plays = append(l.plays, trackID)
	l.mu.Unlock()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestManagerPlaysQueue(t *testing.T) {
	f := newFakeDevice(t)
	var mu sync.Mutex
	var statuses []Status
	m := New(Options{BaseURL: "http://pafs.test:8080", Static: []config.CastDevice{{Name: "wohnzimmer", Addr: f.ln.Addr().String()}}},
		&fakeLib{}, func(s Status) { mu.Lock(); statuses = append(statuses, s); mu.Unlock() }, nil)
	last := func() Status {
		mu.Lock()
		defer mu.Unlock()
		if len(statuses) == 0 {
			return Status{}
		}
		return statuses[len(statuses)-1]
	}
	devs := m.Devices()
	if len(devs) != 1 || devs[0].Name != "wohnzimmer" || !devs[0].Static {
		t.Fatalf("devices: %+v", devs)
	}
	dev := devs[0].ID
	ctx := context.Background()
	anna, bob := User{ID: 1, Name: "anna"}, User{ID: 2, Name: "bob"}
	q := Queue{Items: []Entry{{"u1", 1}, {"u2", 2}, {"u3", 3}, {"u4", 4}, {"u5", 5}}, Current: "u1", Playing: true}

	if err := m.SetQueue(ctx, dev, anna, q); err != nil {
		t.Fatal(err)
	}
	// the current entry and what follows; u3 (FLAC 192 kHz) is skipped
	if got := f.queue(); !slices.Equal(got, []string{"u1", "u2", "u4", "u5"}) {
		t.Fatalf("device queue after load: %v", got)
	}
	f.mu.Lock()
	cid, img1, img2 := f.items[0].contentID, f.items[0].image, f.items[1].image
	f.mu.Unlock()
	if !strings.HasPrefix(cid, "http://pafs.test:8080/api/stream/1?st=tok-1&q=u1.") {
		t.Fatalf("content id %q", cid)
	}
	// the display shows the cover of the release, the app icon when it has none
	if img1 != "http://pafs.test:8080/icons/icon-512.png" || img2 != "http://pafs.test:8080/api/folders/102/cover?st=ctok-1" {
		t.Fatalf("images %q, %q", img1, img2)
	}
	eventually(t, "playing", func() bool { return last().State == "playing" && last().UID == "u1" })

	// the device moves on by itself and holds enough: nothing to hand over
	f.finish()
	eventually(t, "advance to u2", func() bool { return last().UID == "u2" })
	if f.received("QUEUE_INSERT") {
		t.Fatal("the window was touched")
	}

	// another user needs takeover
	var busy BusyError
	if err := m.SetQueue(ctx, dev, bob, q); !errors.As(err, &busy) || busy.Username != "anna" {
		t.Fatalf("takeover without asking: %v", err)
	}

	// queue edited in the browser while u2 plays: no reload, only the rest changes
	q2 := Queue{Items: []Entry{{"u2", 2}, {"u6", 6}, {"u4", 4}}, Current: "u2", Playing: true}
	if err := m.SetQueue(ctx, dev, anna, q2); err != nil {
		t.Fatal(err)
	}
	if got := f.queue(); !slices.Equal(got, []string{"u2", "u6", "u4"}) {
		t.Fatalf("device queue after edit: %v", got)
	}
	if n := strings.Count(strings.Join(f.got, " "), "QUEUE_LOAD"); n != 1 {
		t.Fatalf("queue edit reloaded the device (%d loads)", n)
	}

	if err := m.Control(ctx, dev, Command{Action: "pause"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "paused", func() bool { return last().State == "paused" })
	v := 0.3
	if err := m.Control(ctx, dev, Command{Action: "volume", Volume: &v}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	vol := f.volume
	f.mu.Unlock()
	if vol != 0.3 {
		t.Fatalf("device volume %v", vol)
	}
	if ss := m.Sessions(); len(ss) != 1 || ss[0].Username != "anna" || ss[0].UID != "u2" {
		t.Fatalf("sessions: %+v", ss)
	}

	st, err := m.Stop(ctx, dev)
	if err != nil || st.UID != "u2" || st.PositionMs < 12500 || st.PositionMs > 13000 {
		t.Fatalf("stop: %+v, %v", st, err)
	}
	eventually(t, "app stopped", func() bool { return f.received("STOP") })
	if ss := m.Sessions(); len(ss) != 0 {
		t.Fatalf("sessions after stop: %+v", ss)
	}
	if last().State != "ended" {
		t.Fatalf("last status %+v", last())
	}
	if _, err := m.Stop(ctx, dev); !errors.Is(err, ErrNoSession) {
		t.Fatalf("second stop: %v", err)
	}
}

func TestManagerEndOfQueue(t *testing.T) {
	f := newFakeDevice(t)
	var mu sync.Mutex
	var lastSt Status
	m := New(Options{BaseURL: "http://pafs.test:8080", Static: []config.CastDevice{{Name: "tv", Addr: f.ln.Addr().String()}}},
		&fakeLib{}, func(s Status) { mu.Lock(); lastSt = s; mu.Unlock() }, nil)
	dev := m.Devices()[0].ID
	ctx := context.Background()
	q := Queue{Items: []Entry{{"a", 1}}, Current: "a", Playing: false, PositionMs: 5000}
	if err := m.SetQueue(ctx, dev, User{ID: 1, Name: "anna"}, q); err != nil {
		t.Fatal(err)
	}
	eventually(t, "paused start", func() bool { mu.Lock(); defer mu.Unlock(); return lastSt.State == "paused" })
	// the queue grows while the device plays its last item: the window catches up
	q.Items = append(q.Items, Entry{"b", 2})
	if err := m.SetQueue(ctx, dev, User{ID: 1, Name: "anna"}, q); err != nil {
		t.Fatal(err)
	}
	if got := f.queue(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("device queue: %v", got)
	}
	f.finish()
	eventually(t, "b", func() bool { mu.Lock(); defer mu.Unlock(); return lastSt.UID == "b" })
	f.finish()
	eventually(t, "idle at the end", func() bool { mu.Lock(); defer mu.Unlock(); return lastSt.State == "idle" })

	// only track 3 left: nothing playable on a Cast device
	err := m.SetQueue(ctx, dev, User{ID: 1, Name: "anna"}, Queue{Items: []Entry{{"x", 3}}, Current: "x"})
	if !errors.Is(err, ErrNoPlayable) {
		t.Fatalf("hires only: %v", err)
	}
}
