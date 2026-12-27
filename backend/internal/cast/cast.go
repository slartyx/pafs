// Package cast plays the queue on network devices: Google Cast (Chromecast, Google Home / Nest
// speakers and speaker groups, Google TV, TVs with Cast built in).
//
// pafs is the controller: it finds the devices (mDNS or a fixed list), owns the queue while a
// device plays it and hands the device signed stream URLs. Playback therefore goes on when the
// browser that started it is closed or the phone is locked. The browser only sends the queue and
// commands and follows the state through the live event stream.
package cast

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"plainaudiofs/internal/config"
)

// Device is a cast target in the network.
type Device struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Model  string `json:"model,omitempty"`
	Kind   string `json:"kind"` // cast | cast-group | upnp
	Static bool   `json:"static,omitempty"`

	addr   string // Cast: host:port of the control connection; UPnP: URL of the device description
	missed int    // discovery rounds without an answer
}

// Item is one queue entry as a device gets it.
type Item struct {
	UID         string
	Key         string // uid and hand-over number (the q parameter of URL): unique, comes back with the device's status
	URL         string
	ContentType string
	Title       string
	Artist      string
	Album       string
	Image       string
	DurationMs  int64
	Made        time.Time // its signed links are valid for a day from here
}

// Event is what a renderer reports: a status change of the device.
type Event struct {
	Key         string // Item.Key of the entry the device is on ("" = the one it was on)
	State       string // PLAYING | PAUSED | BUFFERING | IDLE; "" = unchanged
	IdleReason  string // with IDLE: FINISHED | ERROR | CANCELLED | INTERRUPTED
	HasPosition bool
	PositionMs  int64
	DurationMs  int64
	HasVolume   bool
	Volume      float64
	Muted       bool
	Empty       bool   // with IDLE: the device holds no further entry, whatever it was handed
	Gone        bool   // the device left: other app, stopped on the device
	Lost        bool   // the connection broke; the device may well play on
	Err         string // with Gone and Lost: why
}

var (
	errMoved   = errors.New("the device moved on meanwhile")
	errNoMedia = errors.New("nothing is loaded on the device")
)

// trackError: the device refused this one track; the next one may work.
type trackError struct{ msg string }

func (e trackError) Error() string { return e.msg }

// goneError: the device does not play what it was handed any more. idle: nothing else either.
type goneError struct {
	msg  string
	idle bool
}

func (e goneError) Error() string { return e.msg }

// Renderer controls one device over one connection. Load, Rejoin, SetNext, Play, Pause and Seek
// come one at a time (from the session's worker); the rest may come in between.
type Renderer interface {
	// Load replaces what the device plays: items[0] now, the others after it. It may take as long
	// as the device needs for the first audio; a newer Load follows after ctx was cancelled.
	Load(ctx context.Context, items []Item, posMs int64, play, repeatOne bool) error
	// Rejoin picks up what an earlier connection loaded (only Item.Key is set; the device was on
	// items[at]). A goneError when the device does not play it any more.
	Rejoin(ctx context.Context, items []Item, at int) error
	// SetNext replaces the entries after the current one, curKey (errMoved when it is on another).
	SetNext(ctx context.Context, curKey string, next []Item) error
	Play(ctx context.Context) error
	Pause(ctx context.Context) error
	Seek(ctx context.Context, posMs int64) error
	SetVolume(ctx context.Context, level *float64, muted *bool) error // nil = stays as it is
	Poll(ctx context.Context) error                                   // ask for a fresh status
	Stop(ctx context.Context) error                                   // stop playback and the app on the device
	Events() <-chan Event                                             // closed when the renderer is closed or the connection is gone
	LocalIP() net.IP                                                  // our address as the device sees it
	Ahead() int                                                       // entries it holds after the current one (gapless); 0 = one at a time
	Plays(t Track) bool                                               // can decode the file
	Close()
}

// Track is what the library tells the session about a track.
type Track struct {
	ID         int64
	Title      string
	Artist     string
	Album      string
	DurationMs int64
	Format     string // mp3 | flac
	SampleRate int
	CoverID    int64 // the release folder whose cover the device shows; 0 = none known (the app icon)
}

// Library is the part of pafs the sessions need.
type Library interface {
	Tracks(ctx context.Context, ids []int64) (map[int64]Track, error)
	// StreamPath is "/api/stream/{id}?st=…": a URL path the device may fetch for userID.
	StreamPath(ctx context.Context, trackID, userID int64) (string, error)
	// CoverPath is "/api/folders/{id}/cover?st=…": the cover of a release for the device's display.
	CoverPath(ctx context.Context, folderID, userID int64) (string, error)
	RecordPlay(ctx context.Context, userID, trackID int64)

	// running sessions, kept for a restart of pafs
	SaveSession(ctx context.Context, s SavedSession) error // ErrNotSaved: without a queue and nothing stored
	DropSession(ctx context.Context, deviceID, sid string) error
	SavedSessions(ctx context.Context) ([]SavedSession, error)
}

// SavedSession is a running session as it is stored; Queue nil = the stored one is still right.
type SavedSession struct {
	DeviceID string
	SID      string // tells the sessions of a device apart
	UserID   int64
	Queue    []byte // JSON
	State    []byte // JSON
}

type User struct {
	ID   int64
	Name string
}

// Entry is one queue entry from the browser: the uid keeps the same track twice apart.
type Entry struct {
	UID     string `json:"uid"`
	TrackID int64  `json:"trackId"`
}

// Queue starts a device or replaces its queue. Items are in play order (shuffle is done by the
// browser); Current is the uid to play.
type Queue struct {
	Items      []Entry `json:"items"`
	Current    string  `json:"current"`
	PositionMs int64   `json:"positionMs"`
	Playing    bool    `json:"playing"`
	Repeat     string  `json:"repeat"` // off | all | one
	Takeover   bool    `json:"takeover"`
	Sender
}

// Sender numbers the requests of a browser tab: one that was overtaken by a newer one is
// dropped, and the status says up to which request it is current. Seq 0 = not numbered.
type Sender struct {
	Client string `json:"client"`
	Seq    int64  `json:"seq"`
}

// Jump goes to another entry of the queue the server already has.
type Jump struct {
	UID        string `json:"uid"`
	PositionMs int64  `json:"positionMs"`
	Playing    bool   `json:"playing"`
	Sender
}

// Status of a session, sent to every browser.
type Status struct {
	DeviceID   string  `json:"deviceId"`
	Device     string  `json:"device"`
	UserID     int64   `json:"userId"`
	Username   string  `json:"username"`
	UID        string  `json:"uid"`
	TrackID    int64   `json:"trackId"`
	State      string  `json:"state"` // loading | playing | paused | buffering | idle | ended
	PositionMs int64   `json:"positionMs"`
	DurationMs int64   `json:"durationMs"`
	Volume     float64 `json:"volume"`
	Muted      bool    `json:"muted"`
	Error      string  `json:"error,omitempty"`
	Notice     string  `json:"notice,omitempty"`
	Connecting bool    `json:"connecting,omitempty"` // the connection to the device is being restored
	Client     string  `json:"client,omitempty"`     // the last request this status takes into account
	Seq        int64   `json:"seq,omitempty"`
}

var (
	ErrNoDevice   = errors.New("device not found")
	ErrNoSession  = errors.New("nothing is playing on this device")
	ErrNoPlayable = errors.New("nothing in the queue this device can play")
	ErrNoEntry    = errors.New("the entry is not in the device's queue")
	ErrNotSaved   = errors.New("no saved session to update")
)

// BusyError: the device plays the queue of another user; Queue.Takeover replaces it.
type BusyError struct{ Username string }

func (e BusyError) Error() string { return "the device is playing for " + e.Username }

const (
	maxQueue      = 5000
	browseEvery   = time.Minute
	browseWait    = 2 * time.Second
	missedRounds  = 3
	deviceDialTTL = 10 * time.Second
	answerWithin  = 15 * time.Second // a request waits this long for the device; the work goes on after it
)

var uidRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type Options struct {
	BaseURL  string // URL the devices reach pafs at; "" = http://<our address on the device connection>:<Port>
	Port     string // listen port, for the default base URL
	Static   []config.CastDevice
	Discover bool // look for devices (mDNS for Cast)
	UPnP     bool // also UPnP / DLNA renderers (SSDP)
}

type Manager struct {
	opt       Options
	lib       Library
	onStatus  func(Status)
	onDevices func([]Device)

	// replaceable in tests
	dial   func(ctx context.Context, d Device) (Renderer, error)
	browse func(ctx context.Context, wait time.Duration) ([]Device, error)

	mu       sync.Mutex
	devices  map[string]*Device
	sessions map[string]*session
	refresh  chan struct{}

	saveMu sync.Mutex // one write of a saved session at a time
}

// New creates the manager; Run starts the discovery. onStatus and onDevices must not block.
func New(opt Options, lib Library, onStatus func(Status), onDevices func([]Device)) *Manager {
	m := &Manager{
		opt: opt, lib: lib, onStatus: onStatus, onDevices: onDevices,
		dial: func(ctx context.Context, d Device) (Renderer, error) {
			if d.Kind == "upnp" {
				return dialUPnP(ctx, d.addr)
			}
			return dialChromecast(ctx, d.addr)
		},
		devices:  map[string]*Device{},
		sessions: map[string]*session{},
		refresh:  make(chan struct{}, 1),
	}
	m.browse = func(ctx context.Context, wait time.Duration) ([]Device, error) {
		return browseAll(ctx, wait, opt.UPnP)
	}
	for _, d := range opt.Static {
		kind := "cast"
		if strings.HasPrefix(d.Addr, "http://") || strings.HasPrefix(d.Addr, "https://") {
			kind = "upnp" // the URL of its device description
		}
		dev := &Device{ID: staticID(d.Addr), Name: d.Name, Kind: kind, Static: true, addr: d.Addr}
		m.devices[dev.ID] = dev
	}
	return m
}

func staticID(addr string) string {
	addr = strings.TrimPrefix(strings.TrimPrefix(addr, "http://"), "https://")
	return "static-" + strings.Trim(nonID.ReplaceAllString(addr, "-"), "-")
}

var nonID = regexp.MustCompile(`[^A-Za-z0-9]+`)

// browseAll runs the Cast and the UPnP discovery side by side; it fails only when all fail.
func browseAll(ctx context.Context, wait time.Duration, upnp bool) ([]Device, error) {
	type result struct {
		list []Device
		err  error
	}
	ch := make(chan result, 2)
	n := 1
	go func() { l, err := browseCast(ctx, wait); ch <- result{l, err} }()
	if upnp {
		n++
		go func() { l, err := browseUPnP(ctx, wait); ch <- result{l, err} }()
	}
	var all []Device
	var errs []error
	for range n {
		r := <-ch
		all = append(all, r.list...)
		if r.err != nil {
			errs = append(errs, r.err)
		}
	}
	if len(errs) == n {
		return nil, errors.Join(errs...)
	}
	return all, nil
}

// Run looks for devices until ctx ends: on start, every minute and on Refresh.
func (m *Manager) Run(ctx context.Context) {
	if !m.opt.Discover {
		return
	}
	t := time.NewTicker(browseEvery)
	defer t.Stop()
	for {
		found, err := m.browse(ctx, browseWait)
		if err != nil && ctx.Err() == nil {
			slog.Warn("cast: device discovery failed (multicast blocked? see PAFS_CAST_DEVICES)", "err", err)
		}
		m.merge(found, err == nil)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.refresh:
		}
	}
}

// Refresh asks for a discovery round now.
func (m *Manager) Refresh() {
	select {
	case m.refresh <- struct{}{}:
	default:
	}
}

// merge adds found devices and drops the ones not seen for a few rounds.
func (m *Manager) merge(found []Device, complete bool) {
	m.mu.Lock()
	changed := false
	seen := map[string]bool{}
	for _, d := range found {
		if slices.ContainsFunc(m.opt.Static, func(s config.CastDevice) bool { return s.Addr == d.addr }) {
			continue // the fixed entry and its name win
		}
		seen[d.ID] = true
		old := m.devices[d.ID]
		if old == nil || old.Name != d.Name || old.addr != d.addr || old.Model != d.Model {
			changed = true
		}
		d := d
		m.devices[d.ID] = &d
	}
	if complete {
		for id, d := range m.devices {
			if d.Static || seen[id] {
				continue
			}
			if d.missed++; d.missed >= missedRounds && m.sessions[id] == nil {
				delete(m.devices, id)
				changed = true
			}
		}
	}
	m.mu.Unlock()
	if changed && m.onDevices != nil {
		m.onDevices(m.Devices())
	}
}

// Devices returns the known devices sorted by name.
func (m *Manager) Devices() []Device {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]Device, 0, len(m.devices))
	for _, d := range m.devices {
		list = append(list, *d)
	}
	slices.SortFunc(list, func(a, b Device) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return list
}

// Sessions returns the status of every device that is casting.
func (m *Manager) Sessions() []Status {
	m.mu.Lock()
	list := make([]*session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	out := make([]Status, 0, len(list))
	for _, s := range list {
		out = append(out, s.snapshot())
	}
	slices.SortFunc(out, func(a, b Status) int { return strings.Compare(a.Device, b.Device) })
	return out
}

func (m *Manager) session(devID string) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[devID]
}

func (m *Manager) remove(s *session) {
	m.mu.Lock()
	if m.sessions[s.dev.ID] == s {
		delete(m.sessions, s.dev.ID)
	}
	m.mu.Unlock()
}

// invalidError: the request itself is wrong (HTTP 400).
type invalidError struct{ error }

func IsInvalid(err error) bool {
	var e invalidError
	return errors.As(err, &e)
}

func invalid(format string, a ...any) error { return invalidError{fmt.Errorf(format, a...)} }

func validQueue(q *Queue) error {
	if len(q.Items) == 0 || len(q.Items) > maxQueue {
		return invalid("a queue has 1-%d entries", maxQueue)
	}
	seen := make(map[string]bool, len(q.Items))
	for _, e := range q.Items {
		if !uidRe.MatchString(e.UID) || e.TrackID <= 0 || seen[e.UID] {
			return invalid("bad queue entry %q", e.UID)
		}
		seen[e.UID] = true
	}
	if !seen[q.Current] {
		return invalid("current is not in the queue")
	}
	switch q.Repeat {
	case "":
		q.Repeat = "off"
	case "off", "all", "one":
	default:
		return invalid("repeat is off, all or one")
	}
	q.PositionMs = max(q.PositionMs, 0)
	return nil
}

// current is what is known about the device now: its address may have changed.
func (m *Manager) current(d Device) Device {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now := m.devices[d.ID]; now != nil {
		return *now
	}
	return d
}

// SetQueue starts the device with q or replaces its queue. A device another user is casting to
// is only taken over with q.Takeover (else BusyError). It waits for the device, but only so
// long; when the request goes away the work is done all the same.
func (m *Manager) SetQueue(ctx context.Context, devID string, u User, q Queue) error {
	if err := validQueue(&q); err != nil {
		return err
	}
	for {
		m.mu.Lock()
		dev, s := m.devices[devID], m.sessions[devID]
		created := s == nil
		if created {
			if dev == nil {
				m.mu.Unlock()
				return ErrNoDevice
			}
			s = newSession(m, *dev)
			m.sessions[devID] = s
			go s.run()
		}
		m.mu.Unlock()
		done, err := s.setQueue(context.WithoutCancel(ctx), u, q)
		if created {
			go s.work() // now it knows what to play
		}
		if errors.Is(err, errEnded) {
			continue // it ended just now: a new one
		}
		if err != nil {
			return err
		}
		return wait(ctx, done)
	}
}

// wait for the device to carry out a request. No answer in time is no error: what comes of it
// is in the status.
func wait(ctx context.Context, done <-chan error) error {
	if done == nil {
		return nil
	}
	t := time.NewTimer(answerWithin)
	defer t.Stop()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	case <-t.C:
	}
	return nil
}

// Jump plays another entry of the running queue (ErrNoEntry: send the queue instead).
func (m *Manager) Jump(ctx context.Context, devID string, u User, j Jump) error {
	s := m.session(devID)
	if s == nil {
		return ErrNoSession
	}
	done, err := s.jump(u, j)
	if err != nil {
		return err
	}
	return wait(ctx, done)
}

// Command is play, pause, seek (PositionMs) or volume (Volume, Muted).
type Command struct {
	Action     string   `json:"-"`
	PositionMs int64    `json:"positionMs"`
	Volume     *float64 `json:"volume"`
	Muted      *bool    `json:"muted"`
	Sender
}

func (m *Manager) Control(ctx context.Context, devID string, c Command) error {
	s := m.session(devID)
	if s == nil {
		return ErrNoSession
	}
	done, err := s.control(c)
	if err != nil {
		return err
	}
	return wait(ctx, done)
}

// Stop ends the session and returns where it was (to continue in the browser).
func (m *Manager) Stop(ctx context.Context, devID string) (Status, error) {
	s := m.session(devID)
	if s == nil {
		return Status{}, ErrNoSession
	}
	return s.stop()
}

// Restore picks up the sessions a restart of pafs interrupted: the devices play on meanwhile.
// It lists them at once; the connections follow in the background.
func (m *Manager) Restore(ctx context.Context) {
	list, err := m.lib.SavedSessions(ctx)
	if err != nil {
		slog.Error("cast: reading the saved sessions", "err", err)
		return
	}
	for _, sv := range list {
		s, err := restoreSession(m, sv)
		if err != nil {
			slog.Warn("cast: a saved session is not usable", "device", sv.DeviceID, "err", err)
			m.lib.DropSession(ctx, sv.DeviceID, sv.SID)
			continue
		}
		m.mu.Lock()
		if m.devices[s.dev.ID] == nil {
			d := s.dev
			m.devices[d.ID] = &d // until the discovery finds it again
		}
		m.sessions[s.dev.ID] = s
		m.mu.Unlock()
		go s.run()
		go s.work()
	}
}

// dockerNet: the default address range of Docker bridge networks.
var dockerNet = &net.IPNet{IP: net.IPv4(172, 16, 0, 0), Mask: net.CIDRMask(12, 32)}

var warnBridge sync.Once

// baseURL is where the device fetches the audio.
func (m *Manager) baseURL(r Renderer) string {
	if m.opt.BaseURL != "" {
		return m.opt.BaseURL
	}
	ip := r.LocalIP()
	if ip == nil {
		ip = net.IPv4(127, 0, 0, 1)
	}
	u := "http://" + net.JoinHostPort(ip.String(), m.opt.Port)
	if dockerNet.Contains(ip) {
		warnBridge.Do(func() {
			slog.Warn("cast: pafs runs in a Docker bridge network, devices cannot reach "+u+
				"; use docker-compose.cast.yml (host network) or set PAFS_CAST_BASE_URL", "addr", u)
		})
	}
	return u
}
