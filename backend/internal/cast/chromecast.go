package cast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// chromecast is the Renderer for Google Cast devices. It launches Google's default media
// receiver and hands it a queue (QUEUE_LOAD, QUEUE_INSERT, QUEUE_REMOVE). The device preloads
// the next item itself, so tracks follow each other without a gap.
type chromecast struct {
	c      *conn
	events chan Event
	quit   chan struct{}
	once   sync.Once

	// mu guards the state below and is never held while waiting for the device: the answers and
	// the status messages are processed meanwhile. The commands themselves come one at a time.
	mu         sync.Mutex
	transport  string // transport id of the receiver app
	appSession string
	seen       bool          // the app was in a receiver status: from then on its absence means something
	absent     int           // receiver statuses in a row without the app
	media      int64         // mediaSessionId, 0 = none (yet)
	items      []queued      // mirror of the device queue since the last QUEUE_LOAD, in order
	at         int           // index in items the device is on
	rejoined   bool          // the mirror is from an earlier connection, not checked yet
	loadID     int64         // requestId of the last QUEUE_LOAD
	joined     chan struct{} // closed when the device reports an entry of the last QUEUE_LOAD
	asked      int           // item id a status was asked for because it said too little
}

type queued struct {
	id  int // item id given by the device, 0 until known
	key string
}

// castWindow: entries a Cast device holds after the current one. Enough to play on through a
// dropped connection or a restart of pafs. With titles cut to maxText the whole window stays
// below the 64 KB a message may have.
const (
	castWindow = 20
	maxText    = 160 // characters of a title, artist or album on the device's display
)

func dialChromecast(ctx context.Context, addr string) (*chromecast, error) {
	c, err := dialCast(ctx, addr)
	if err != nil {
		return nil, err
	}
	cc := &chromecast{c: c, events: make(chan Event, 64), quit: make(chan struct{})}
	go cc.loop()
	return cc, nil
}

func (cc *chromecast) Events() <-chan Event { return cc.events }

// Ahead: the receiver takes a queue and preloads the next item.
func (cc *chromecast) Ahead() int { return castWindow }

// Plays: MP3, and FLAC up to 96 kHz (Google's list of supported media).
func (cc *chromecast) Plays(t Track) bool { return CastPlays(t) }

// CastPlays: a Google Cast device plays the file (also for casting from the browser).
func CastPlays(t Track) bool {
	return !(t.Format == "flac" && t.SampleRate > castMaxFlacRate)
}

func (cc *chromecast) LocalIP() net.IP {
	if a, ok := cc.c.localAddr().(*net.TCPAddr); ok {
		return a.IP
	}
	return nil
}

func (cc *chromecast) Close() {
	cc.once.Do(func() {
		close(cc.quit)
		cc.c.close(nil)
	})
}

// ---------- receiver app ----------

type receiverStatus struct {
	Type   string `json:"type"`
	Reason string `json:"reason"`
	Status struct {
		Applications []struct {
			AppID       string `json:"appId"`
			IdleScreen  bool   `json:"isIdleScreen"`
			DisplayName string `json:"displayName"`
			SessionID   string `json:"sessionId"`
			TransportID string `json:"transportId"`
		} `json:"applications"`
		Volume *struct {
			Level *float64 `json:"level"`
			Muted *bool    `json:"muted"`
		} `json:"volume"`
	} `json:"status"`
}

// launch starts the default media receiver (or finds it running) and connects to it.
func (cc *chromecast) launch(ctx context.Context) error {
	cc.mu.Lock()
	have := cc.transport != ""
	cc.mu.Unlock()
	if have {
		return nil
	}
	m, err := cc.c.request(ctx, nsReceiver, receiverID, map[string]any{"type": "LAUNCH", "appId": defaultMediaReceiver})
	deadline := time.Now().Add(20 * time.Second)
	for {
		if err != nil {
			return err
		}
		var st receiverStatus
		json.Unmarshal([]byte(m.payload), &st)
		if st.Type == "LAUNCH_ERROR" {
			return fmt.Errorf("the device refused to start the player: %s", st.Reason)
		}
		if ok, err := cc.connectApp(st); ok || err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("the player did not start on the device")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		m, err = cc.c.request(ctx, nsReceiver, receiverID, map[string]any{"type": "GET_STATUS"})
	}
}

// connectApp connects to the default media receiver if st says it runs.
func (cc *chromecast) connectApp(st receiverStatus) (bool, error) {
	for _, a := range st.Status.Applications {
		if a.AppID == defaultMediaReceiver && a.TransportID != "" {
			cc.mu.Lock()
			cc.transport, cc.appSession = a.TransportID, a.SessionID
			cc.mu.Unlock()
			return true, cc.c.send(nsConnection, a.TransportID, map[string]any{"type": "CONNECT"})
		}
	}
	return false, nil
}

// ---------- media ----------

func shorten(s string) string {
	if r := []rune(s); len(r) > maxText {
		return string(r[:maxText-1]) + "…"
	}
	return s
}

func mediaInfo(it Item) map[string]any {
	meta := map[string]any{"metadataType": 3, "title": shorten(it.Title)} // 3 = MusicTrackMediaMetadata
	if it.Artist != "" {
		meta["artist"] = shorten(it.Artist)
	}
	if it.Album != "" {
		meta["albumName"] = shorten(it.Album)
	}
	if it.Image != "" {
		meta["images"] = []map[string]string{{"url": it.Image}}
	}
	m := map[string]any{
		"contentId": it.URL, "contentUrl": it.URL, "contentType": it.ContentType,
		"streamType": "BUFFERED", "metadata": meta,
	}
	if it.DurationMs > 0 {
		m["duration"] = float64(it.DurationMs) / 1000
	}
	return m
}

func queueItems(list []Item) []map[string]any {
	out := make([]map[string]any, len(list))
	for i, it := range list {
		out[i] = map[string]any{"media": mediaInfo(it), "autoplay": true, "preloadTime": 15}
	}
	return out
}

// uidOf reads the queue entry back from a content id (…&q=<uid>.<n>).
func uidOf(contentID string) string {
	q := entryOf(contentID)
	if i := strings.LastIndexByte(q, '.'); i > 0 {
		return q[:i]
	}
	return q
}

// entryOf is the q parameter: the entry and its load number, unique per hand-over (Item.Key).
func entryOf(contentID string) string {
	u, err := url.Parse(contentID)
	if err != nil {
		return ""
	}
	return u.Query().Get("q")
}

type mediaStatus struct {
	MediaSessionID int64   `json:"mediaSessionId"`
	PlayerState    string  `json:"playerState"`
	IdleReason     string  `json:"idleReason"`
	CurrentTime    float64 `json:"currentTime"`
	CurrentItemID  int     `json:"currentItemId"`
	Media          *struct {
		ContentID string  `json:"contentId"`
		Duration  float64 `json:"duration"`
	} `json:"media"`
	Items []deviceItem `json:"items"`
}

type deviceItem struct {
	ItemID int `json:"itemId"`
	Media  *struct {
		ContentID string `json:"contentId"`
	} `json:"media"`
}

type mediaMessage struct {
	Type      string        `json:"type"`
	RequestID int64         `json:"requestId"`
	Reason    string        `json:"reason"`
	Status    []mediaStatus `json:"status"`
	ItemIDs   []int         `json:"itemIds"`
	Items     []deviceItem  `json:"items"`
}

// reply reads the answer to a media command: an error for the error replies of the receiver.
func (cc *chromecast) reply(m castMessage, command any) (mediaMessage, error) {
	var mm mediaMessage
	json.Unmarshal([]byte(m.payload), &mm)
	switch mm.Type {
	case "LOAD_FAILED":
		return mm, trackError{"the device cannot play it"}
	case "LOAD_CANCELLED", "INVALID_REQUEST", "INVALID_PLAYER_STATE", "ERROR":
		reason := mm.Reason
		if reason == "" {
			reason = strings.ToLower(mm.Type)
		}
		return mm, fmt.Errorf("cast: %v: %s", command, reason)
	}
	return mm, nil
}

// mediaRequest sends a command for what is loaded.
func (cc *chromecast) mediaRequest(ctx context.Context, body map[string]any) (mediaMessage, error) {
	cc.mu.Lock()
	transport, media := cc.transport, cc.media
	cc.mu.Unlock()
	if media == 0 {
		return mediaMessage{}, errNoMedia
	}
	body["mediaSessionId"] = media
	m, err := cc.c.request(ctx, nsMedia, transport, body)
	if err != nil {
		return mediaMessage{}, err
	}
	return cc.reply(m, body["type"])
}

// itemIDs asks for the ids of the device queue and learns the ones of the mirror from them (the
// device numbers items itself). nil when the device does not tell. After Rejoin the mirror may
// differ from the device queue: then the device is asked what is behind the ids.
func (cc *chromecast) itemIDs(ctx context.Context) ([]int, error) {
	mm, err := cc.mediaRequest(ctx, map[string]any{"type": "QUEUE_GET_ITEM_IDS"})
	if err != nil || mm.Type != "QUEUE_ITEM_IDS" {
		return nil, err
	}
	cc.mu.Lock()
	ask := cc.rejoined && slices.ContainsFunc(cc.items, func(q queued) bool { return q.id == 0 })
	cc.mu.Unlock()
	if ask && len(mm.ItemIDs) > 0 {
		c, cancel := context.WithTimeout(ctx, 3*time.Second) // a device that does not know the command
		if full, err := cc.mediaRequest(c, map[string]any{"type": "QUEUE_GET_ITEMS", "itemIds": mm.ItemIDs}); err == nil {
			cc.mu.Lock()
			cc.learn(full.Items)
			cc.mu.Unlock()
		}
		cancel()
	}
	cc.mu.Lock()
	defer cc.mu.Unlock()
	known := map[int]bool{}
	var unknown []int
	for i, it := range cc.items {
		if it.id != 0 {
			known[it.id] = true
		} else {
			unknown = append(unknown, i)
		}
	}
	var extra []int
	for _, id := range mm.ItemIDs {
		if !known[id] {
			extra = append(extra, id)
		}
	}
	// what was added last is at the end
	if d := len(extra) - len(unknown); d >= 0 && !cc.rejoined {
		for i, j := range unknown {
			cc.items[j].id = extra[d+i]
		}
	}
	return mm.ItemIDs, nil
}

func mirrorOf(items []Item) []queued {
	out := make([]queued, len(items))
	for i, it := range items {
		out[i].key = it.Key
	}
	return out
}

func (cc *chromecast) Load(ctx context.Context, items []Item, posMs int64, play, repeatOne bool) error {
	if err := cc.launch(ctx); err != nil {
		return err
	}
	list := queueItems(items)
	list[0]["autoplay"] = play
	repeat := "REPEAT_OFF"
	if repeatOne {
		repeat = "REPEAT_SINGLE"
	}
	id, joined := cc.c.nextID.Add(1), make(chan struct{})
	cc.mu.Lock()
	cc.media, cc.at, cc.asked, cc.loadID, cc.joined = 0, 0, 0, id, joined
	cc.items, cc.rejoined = mirrorOf(items), false
	transport := cc.transport
	cc.mu.Unlock()
	m, err := cc.c.requestFor(ctx, nsMedia, transport, map[string]any{
		"type": "QUEUE_LOAD", "items": list, "startIndex": 0, "repeatMode": repeat, "currentTime": float64(posMs) / 1000,
	}, id, loadTimeout, joined)
	if err == nil {
		var mm mediaMessage
		if mm, err = cc.reply(m, "QUEUE_LOAD"); err == nil {
			cc.mu.Lock()
			for _, st := range mm.Status {
				if cc.media == 0 {
					cc.media = st.MediaSessionID
				}
			}
			cc.mu.Unlock()
		}
	}
	if err != nil && !errors.Is(err, errJoined) {
		return err
	}
	cc.itemIDs(ctx) // SetNext asks again if this fails
	return nil
}

func (cc *chromecast) SetNext(ctx context.Context, curKey string, next []Item) error {
	ids, err := cc.itemIDs(ctx)
	if errors.Is(err, errLost) || errors.Is(err, errNoMedia) {
		return err
	}
	cc.mu.Lock()
	if cc.at >= len(cc.items) || cc.items[cc.at].key != curKey {
		cc.mu.Unlock()
		return errMoved
	}
	have := cc.items[cc.at:]
	k := 1 // the current one stays, and what follows it as wanted
	for k < len(have) && k <= len(next) && have[k].key == next[k-1].Key && have[k].id != 0 {
		k++
	}
	if have[0].id == 0 {
		cc.mu.Unlock()
		return errors.New("cast: the device does not tell its queue")
	}
	kept := append([]queued{}, have[:k]...)
	stays := map[int]bool{}
	for _, it := range kept {
		stays[it.id] = true
	}
	// drop what was played, what no longer follows and what an unanswered insert left behind
	if ids == nil {
		for _, it := range cc.items {
			ids = append(ids, it.id)
		}
	}
	var remove []int
	for _, id := range ids {
		if id != 0 && !stays[id] {
			remove = append(remove, id)
		}
	}
	cc.mu.Unlock()
	if len(remove) > 0 {
		if _, err := cc.mediaRequest(ctx, map[string]any{"type": "QUEUE_REMOVE", "itemIds": remove}); err != nil {
			return err
		}
	}
	add := next[k-1:]
	cc.setItems(append(kept, mirrorOf(add)...))
	cc.mu.Lock()
	cc.rejoined = false
	cc.mu.Unlock()
	if len(add) == 0 {
		return nil
	}
	if _, err := cc.mediaRequest(ctx, map[string]any{"type": "QUEUE_INSERT", "items": queueItems(add)}); err != nil {
		cc.setItems(kept)
		return err
	}
	cc.itemIDs(ctx)
	return nil
}

// setItems replaces the mirror; the device stays on the entry it is on.
func (cc *chromecast) setItems(items []queued) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	key := ""
	if cc.at < len(cc.items) {
		key = cc.items[cc.at].key
	}
	cc.items, cc.at = append([]queued{}, items...), 0
	for i, it := range cc.items {
		if it.key == key {
			cc.at = i
		}
	}
}

// Rejoin finds what an earlier connection loaded.
func (cc *chromecast) Rejoin(ctx context.Context, items []Item, at int) error {
	m, err := cc.c.request(ctx, nsReceiver, receiverID, map[string]any{"type": "GET_STATUS"})
	if err != nil {
		return err
	}
	var rs receiverStatus
	json.Unmarshal([]byte(m.payload), &rs)
	ok, err := cc.connectApp(rs)
	if err != nil {
		return err
	}
	if !ok {
		return goneError{msg: rs.goneMessage("")}
	}
	cc.mu.Lock()
	cc.items, cc.at, cc.joined, cc.rejoined = mirrorOf(items), at, nil, true
	transport := cc.transport
	cc.mu.Unlock()
	m, err = cc.c.request(ctx, nsMedia, transport, map[string]any{"type": "GET_STATUS"})
	if err != nil {
		return err
	}
	var mm mediaMessage
	json.Unmarshal([]byte(m.payload), &mm)
	if len(mm.Status) == 0 || mm.Status[0].PlayerState == "IDLE" {
		return goneError{msg: "stopped on the device", idle: true}
	}
	// the answer also runs through process, which reports it to the session
	cc.mu.Lock()
	defer cc.mu.Unlock()
	i, other := cc.entry(mm.Status[0])
	if other {
		return goneError{msg: "taken over by another app"}
	}
	if i >= 0 { // else it does not say what it plays: nothing speaks against our entry
		cc.at = i
	}
	cc.media = mm.Status[0].MediaSessionID
	return nil
}

func (cc *chromecast) Play(ctx context.Context) error {
	_, err := cc.mediaRequest(ctx, map[string]any{"type": "PLAY"})
	return err
}

func (cc *chromecast) Pause(ctx context.Context) error {
	_, err := cc.mediaRequest(ctx, map[string]any{"type": "PAUSE"})
	return err
}

func (cc *chromecast) Seek(ctx context.Context, posMs int64) error {
	_, err := cc.mediaRequest(ctx, map[string]any{"type": "SEEK", "currentTime": float64(posMs) / 1000})
	return err
}

// SetVolume sets the device volume (level and mute go in separate messages).
func (cc *chromecast) SetVolume(ctx context.Context, level *float64, muted *bool) error {
	set := func(volume map[string]any) error {
		_, err := cc.c.request(ctx, nsReceiver, receiverID, map[string]any{"type": "SET_VOLUME", "volume": volume})
		return err
	}
	if level != nil {
		if err := set(map[string]any{"level": *level}); err != nil {
			return err
		}
	}
	if muted != nil {
		return set(map[string]any{"muted": *muted})
	}
	return nil
}

func (cc *chromecast) Poll(ctx context.Context) error {
	cc.mu.Lock()
	transport, media := cc.transport, cc.media
	cc.mu.Unlock()
	if transport == "" {
		return errNoMedia
	}
	return cc.askStatus(transport, media)
}

// askStatus asks for a media status; the answer arrives like any other status.
func (cc *chromecast) askStatus(transport string, media int64) error {
	body := map[string]any{"type": "GET_STATUS", "requestId": cc.c.nextID.Add(1)}
	if media != 0 {
		body["mediaSessionId"] = media
	}
	return cc.c.send(nsMedia, transport, body)
}

// Stop ends the player app: a TV goes back to its home screen.
func (cc *chromecast) Stop(ctx context.Context) error {
	cc.mu.Lock()
	app := cc.appSession
	cc.mu.Unlock()
	if app == "" {
		return nil
	}
	_, err := cc.c.request(ctx, nsReceiver, receiverID, map[string]any{"type": "STOP", "sessionId": app})
	return err
}

// ---------- status from the device ----------

func (cc *chromecast) loop() {
	defer close(cc.events)
	for {
		select {
		case <-cc.quit:
			return
		case <-cc.c.done:
			select {
			case <-cc.quit:
			default:
				cc.emit(Event{Lost: true, Err: cc.c.Err().Error()})
			}
			return
		case m := <-cc.c.msgs:
			if ev, ok := cc.process(m); ok {
				cc.emit(ev)
			}
		}
	}
}

func (cc *chromecast) emit(ev Event) {
	select {
	case cc.events <- ev:
	case <-cc.quit:
	}
}

// goneMessage says why the player app is not running any more.
func (st receiverStatus) goneMessage(appSession string) string {
	for _, a := range st.Status.Applications {
		if a.SessionID != appSession && !a.IdleScreen && a.DisplayName != "" && a.AppID != defaultMediaReceiver {
			return "taken over by " + a.DisplayName
		}
	}
	return "stopped on the device"
}

func (cc *chromecast) process(m castMessage) (Event, bool) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	switch m.namespace {
	case nsConnection:
		if cc.transport != "" && m.source == cc.transport && strings.Contains(m.payload, `"CLOSE"`) {
			return Event{Gone: true, Err: "stopped on the device"}, true
		}
	case nsReceiver:
		return cc.receiverStatus(m.payload)
	case nsMedia:
		return cc.mediaStatus(m.payload)
	}
	return Event{}, false
}

func (cc *chromecast) receiverStatus(payload string) (Event, bool) {
	var st receiverStatus
	if json.Unmarshal([]byte(payload), &st) != nil || st.Type != "RECEIVER_STATUS" {
		return Event{}, false
	}
	if cc.appSession != "" {
		ours := false
		for _, a := range st.Status.Applications {
			ours = ours || a.SessionID == cc.appSession
		}
		switch {
		case ours:
			cc.seen, cc.absent = true, 0
		case cc.seen:
			// a single status without the app may be an incomplete one: ask once more
			if cc.absent++; cc.absent > 1 {
				return Event{Gone: true, Err: st.goneMessage(cc.appSession)}, true
			}
			cc.c.send(nsReceiver, receiverID, map[string]any{"type": "GET_STATUS", "requestId": cc.c.nextID.Add(1)})
		}
	}
	if v := st.Status.Volume; v != nil && v.Level != nil {
		ev := Event{HasVolume: true, Volume: *v.Level}
		if v.Muted != nil {
			ev.Muted = *v.Muted
		}
		return ev, true
	}
	return Event{}, false
}

// find is the index of a content id in the mirror, -1 = not there (cc.mu held).
func (cc *chromecast) find(contentID string) int {
	return slices.IndexFunc(cc.items, func(q queued) bool { return contentID != "" && q.key == entryOf(contentID) })
}

// learn takes over the item ids the device tells (cc.mu held).
func (cc *chromecast) learn(items []deviceItem) {
	for _, it := range items {
		if it.Media != nil && it.ItemID != 0 {
			if j := cc.find(it.Media.ContentID); j >= 0 {
				cc.items[j].id = it.ItemID
			}
		}
	}
}

// entry finds the entry of the mirror a status is about and learns item ids on the way. other:
// the status names something that is not in the mirror.
func (cc *chromecast) entry(st mediaStatus) (i int, other bool) {
	cc.learn(st.Items)
	if st.Media != nil && st.Media.ContentID != "" {
		j := cc.find(st.Media.ContentID)
		if j >= 0 && st.CurrentItemID != 0 {
			cc.items[j].id = st.CurrentItemID
		}
		return j, j < 0
	}
	if st.CurrentItemID != 0 {
		if j := slices.IndexFunc(cc.items, func(q queued) bool { return q.id == st.CurrentItemID }); j >= 0 {
			return j, false
		}
	}
	return -1, false
}

func (cc *chromecast) mediaStatus(payload string) (Event, bool) {
	var mm mediaMessage
	if json.Unmarshal([]byte(payload), &mm) != nil {
		return Event{}, false
	}
	if mm.Type == "LOAD_FAILED" && mm.RequestID == cc.loadID && cc.at < len(cc.items) {
		return Event{Key: cc.items[cc.at].key, State: "IDLE", IdleReason: "ERROR"}, true
	}
	if mm.Type != "MEDIA_STATUS" {
		return Event{}, false
	}
	if len(mm.Status) == 0 {
		if cc.media == 0 {
			return Event{}, false
		}
		return Event{State: "IDLE", IdleReason: "CANCELLED"}, true // the media session is gone (stopped on the device)
	}
	st := mm.Status[0]
	i, other := cc.entry(st)
	active := st.PlayerState == "PLAYING" || st.PlayerState == "BUFFERING" || st.PlayerState == "PAUSED"
	switch {
	case i >= 0:
		if st.MediaSessionID != 0 && (cc.media == 0 || active) {
			cc.media = st.MediaSessionID // also when the answer to the load never came
		}
		if st.MediaSessionID != cc.media {
			return Event{}, false
		}
		cc.at = i
		if active && cc.joined != nil {
			close(cc.joined)
			cc.joined = nil
		}
	case cc.media == 0:
		return Event{}, false // what played before our load
	case other:
		// another sender put its own media into the same player app
		if st.MediaSessionID != cc.media && st.PlayerState == "PLAYING" && entryOf(st.Media.ContentID) == "" {
			return Event{Gone: true, Err: "taken over by another app"}, true
		}
		return Event{}, false
	case st.MediaSessionID != 0 && st.MediaSessionID != cc.media:
		return Event{}, false // an old session
	case st.CurrentItemID != 0 && active && cc.at < len(cc.items) && cc.items[cc.at].id != 0:
		// it moved to an item whose number is not known yet: a full status tells which one
		if cc.asked != st.CurrentItemID {
			cc.asked = st.CurrentItemID
			cc.askStatus(cc.transport, cc.media)
		}
		return Event{}, false
	}
	ev := Event{State: st.PlayerState, IdleReason: st.IdleReason}
	if cc.at < len(cc.items) {
		ev.Key = cc.items[cc.at].key
	}
	if st.Media != nil {
		ev.DurationMs = int64(st.Media.Duration * 1000)
	}
	if st.PlayerState != "IDLE" || st.IdleReason == "FINISHED" {
		ev.HasPosition, ev.PositionMs = true, int64(st.CurrentTime*1000)
	}
	return ev, true
}
