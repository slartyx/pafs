package cast

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UPnP / DLNA media renderers: Kodi, Denon / Marantz HEOS, smart TVs, AV receivers.
//
// Discovery: an SSDP M-SEARCH for MediaRenderer devices (answers come by unicast), then the
// device description (friendly name, model, service URLs). Control: SOAP on AVTransport (load,
// play, pause, seek, stop; SetNextAVTransportURI for gapless playback where the device offers
// it) and RenderingControl (volume). Renderers send no reliable events, so the state and the
// position are polled: every second while playing, every few seconds otherwise.

const (
	rendererType = "urn:schemas-upnp-org:device:MediaRenderer:1"
	maxXML       = 256 << 10
	// DLNA flags: streaming transfer, byte ranges (seeking) supported
	dlnaFlags = "DLNA.ORG_OP=01;DLNA.ORG_CI=0;DLNA.ORG_FLAGS=01700000000000000000000000000000"
)

var (
	ssdpGroup = &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}

	// replaceable in tests
	upnpPollPlaying = time.Second
	upnpPollIdle    = 3 * time.Second
	upnpStartGrace  = 10 * time.Second // a loaded track that does not start by then failed

	// LAN devices: no proxy from the environment, short timeouts
	upnpHTTP = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, MaxIdleConnsPerHost: 2,
		ResponseHeaderTimeout: 5 * time.Second,
	}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }} // a device answers itself
)

// DLNAFeatures is the contentFeatures.dlna.org value for a stream of contentType.
func DLNAFeatures(contentType string) string {
	if contentType == "audio/mpeg" {
		return "DLNA.ORG_PN=MP3;" + dlnaFlags
	}
	return dlnaFlags
}

// ---------- discovery ----------

func browseUPnP(ctx context.Context, wait time.Duration) ([]Device, error) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	q := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: " +
		rendererType + "\r\nUSER-AGENT: pafs UPnP/1.1\r\n\r\n"
	if err := sendMulticast(c, []byte(q), ssdpGroup, 2); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	var locations []string
	seen := map[string]bool{}
	buf := make([]byte, 4096)
	for {
		c.SetReadDeadline(deadline)
		n, from, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			break // deadline
		}
		if loc := ssdpLocation(buf[:n], from.Addr()); loc != "" && !seen[loc] {
			seen[loc] = true
			locations = append(locations, loc)
		}
	}
	// the descriptions, a few at a time
	out := make([]Device, len(locations))
	ok := make([]bool, len(locations))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, loc := range locations {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			dctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if info, err := fetchDescription(dctx, loc); err == nil {
				out[i], ok[i] = info.device(), true
			}
		}()
	}
	wg.Wait()
	var list []Device
	for i := range out {
		if ok[i] {
			list = append(list, out[i])
		}
	}
	return list, nil
}

// ssdpLocation reads the description URL from an M-SEARCH answer. It has to be on the device that
// answered (anybody in the network can answer, and pafs would fetch whatever URL it is told).
func ssdpLocation(pkt []byte, from netip.Addr) string {
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(pkt)), nil)
	if err != nil {
		return ""
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("St"), "MediaRenderer") {
		return ""
	}
	loc := resp.Header.Get("Location")
	u, err := url.Parse(loc)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	if a, err := netip.ParseAddr(u.Hostname()); err != nil || a.Unmap() != from.Unmap() {
		slog.Debug("upnp: answer ignored, its description is on another host", "from", from, "location", loc)
		return ""
	}
	return loc
}

type upnpService struct {
	typ     string // e.g. urn:schemas-upnp-org:service:AVTransport:1
	control string // absolute URL
	scpd    string // absolute URL of the service description
}

// upnpInfo is a renderer as its description tells it.
type upnpInfo struct {
	location string
	name     string
	model    string
	udn      string
	avt      upnpService
	rc       upnpService
	cm       upnpService
}

func (i *upnpInfo) device() Device {
	id := strings.ToLower(strings.TrimPrefix(i.udn, "uuid:"))
	if id == "" {
		id = i.location
	}
	return Device{ID: "upnp-" + id, Name: i.name, Model: i.model, Kind: "upnp", addr: i.location}
}

type xmlService struct {
	ServiceType string `xml:"serviceType"`
	SCPDURL     string `xml:"SCPDURL"`
	ControlURL  string `xml:"controlURL"`
}

type xmlDevice struct {
	DeviceType   string       `xml:"deviceType"`
	FriendlyName string       `xml:"friendlyName"`
	Manufacturer string       `xml:"manufacturer"`
	ModelName    string       `xml:"modelName"`
	UDN          string       `xml:"UDN"`
	Services     []xmlService `xml:"serviceList>service"`
	Devices      []xmlDevice  `xml:"deviceList>device"`
}

// renderer finds the MediaRenderer in a device tree (AV receivers nest it).
func (d *xmlDevice) renderer() *xmlDevice {
	if strings.Contains(d.DeviceType, ":MediaRenderer:") {
		return d
	}
	for i := range d.Devices {
		if r := d.Devices[i].renderer(); r != nil {
			return r
		}
	}
	return nil
}

func getXML(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := upnpHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("upnp: %s: %s", u, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxXML))
}

func parseDescription(location string, data []byte) (*upnpInfo, error) {
	var root struct {
		URLBase string    `xml:"URLBase"`
		Device  xmlDevice `xml:"device"`
	}
	if err := xml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("upnp: description: %w", err)
	}
	base, err := url.Parse(location)
	if err != nil {
		return nil, err
	}
	// everything has to be on the device itself; only a device given by name (PAFS_CAST_DEVICES) may
	// call itself by its address
	host, hostErr := netip.ParseAddr(base.Hostname())
	own := func(u *url.URL) bool {
		if hostErr != nil {
			return true
		}
		a, err := netip.ParseAddr(u.Hostname())
		return err == nil && a.Unmap() == host.Unmap()
	}
	if root.URLBase != "" {
		if b, err := url.Parse(strings.TrimSpace(root.URLBase)); err == nil && b.Host != "" && own(b) {
			base = b
		}
	}
	abs := func(ref string) string {
		r, err := url.Parse(strings.TrimSpace(ref))
		if err != nil || ref == "" {
			return ""
		}
		if r = base.ResolveReference(r); (r.Scheme != "http" && r.Scheme != "https") || !own(r) {
			return ""
		}
		return r.String()
	}
	d := root.Device.renderer()
	if d == nil {
		d = &root.Device // some renderers announce another root type
	}
	info := &upnpInfo{location: location, name: strings.TrimSpace(d.FriendlyName), model: strings.TrimSpace(d.ModelName), udn: strings.TrimSpace(d.UDN)}
	if info.name == "" {
		info.name = base.Hostname()
	}
	for _, s := range d.Services {
		svc := upnpService{typ: strings.TrimSpace(s.ServiceType), control: abs(s.ControlURL), scpd: abs(s.SCPDURL)}
		switch {
		case strings.HasPrefix(svc.typ, "urn:schemas-upnp-org:service:AVTransport:"):
			info.avt = svc
		case strings.HasPrefix(svc.typ, "urn:schemas-upnp-org:service:RenderingControl:"):
			info.rc = svc
		case strings.HasPrefix(svc.typ, "urn:schemas-upnp-org:service:ConnectionManager:"):
			info.cm = svc
		}
	}
	if info.avt.control == "" {
		return nil, errors.New("upnp: no AVTransport service: not a media renderer")
	}
	return info, nil
}

func fetchDescription(ctx context.Context, location string) (*upnpInfo, error) {
	data, err := getXML(ctx, location)
	if err != nil {
		return nil, err
	}
	return parseDescription(location, data)
}

// ---------- SOAP ----------

type soapError struct {
	code string
	desc string
}

func (e soapError) Error() string { return "upnp: " + strings.TrimSpace(e.code+" "+e.desc) }

// soap calls action on svc. args keep their order (some renderers care); the answer is the
// out arguments by name.
func soap(ctx context.Context, svc upnpService, action string, args ...[2]string) (map[string]string, error) {
	if svc.control == "" {
		return nil, fmt.Errorf("upnp: %s: service missing", action)
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` +
		`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">` +
		`<s:Body><u:` + action + ` xmlns:u="` + svc.typ + `">`)
	for _, a := range args {
		b.WriteString("<" + a[0] + ">")
		xml.EscapeText(&b, []byte(a[1]))
		b.WriteString("</" + a[0] + ">")
	}
	b.WriteString(`</u:` + action + `></s:Body></s:Envelope>`)
	req, err := http.NewRequestWithContext(ctx, "POST", svc.control, strings.NewReader(b.String()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+svc.typ+"#"+action+`"`)
	resp, err := upnpHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxXML))
	if err != nil {
		return nil, err
	}
	out := soapValues(data)
	if resp.StatusCode != 200 {
		if out["errorCode"] != "" || out["errorDescription"] != "" {
			return nil, soapError{code: out["errorCode"], desc: out["errorDescription"]}
		}
		return nil, fmt.Errorf("upnp: %s: %s", action, resp.Status)
	}
	return out, nil
}

// soapValues collects the text of every leaf element by its local name (the out arguments of
// an answer, or errorCode / errorDescription of a fault).
func soapValues(data []byte) map[string]string {
	out := map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var name string
	var text strings.Builder
	leaf := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name, leaf = t.Name.Local, true
			text.Reset()
		case xml.CharData:
			if leaf {
				text.Write(t)
			}
		case xml.EndElement:
			if leaf && t.Name.Local == name {
				out[name] = strings.TrimSpace(text.String())
			}
			leaf = false
		}
	}
}

var instance = [2]string{"InstanceID", "0"}

// hms formats milliseconds as H:MM:SS (REL_TIME, DIDL duration).
func hms(ms int64) string {
	s := max(ms, 0) / 1000
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// parseHMS reads H:MM:SS[.fff] (NOT_IMPLEMENTED and the like give 0).
func parseHMS(v string) int64 {
	parts := strings.Split(strings.TrimSpace(v), ":")
	if len(parts) != 3 {
		return 0
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	sec, err3 := strconv.ParseFloat(parts[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0
	}
	return int64(h)*3600000 + int64(m)*60000 + int64(sec*1000)
}

// didl is the DIDL-Lite metadata of an item (title, artist, album, cover, duration).
func didl(it Item) string {
	esc := func(s string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" ` +
		`xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/"><item id="pafs-` + esc(it.UID) + `" parentID="0" restricted="1">`)
	b.WriteString("<dc:title>" + esc(it.Title) + "</dc:title>")
	if it.Artist != "" {
		b.WriteString("<upnp:artist>" + esc(it.Artist) + "</upnp:artist><dc:creator>" + esc(it.Artist) + "</dc:creator>")
	}
	if it.Album != "" {
		b.WriteString("<upnp:album>" + esc(it.Album) + "</upnp:album>")
	}
	if it.Image != "" {
		b.WriteString("<upnp:albumArtURI>" + esc(it.Image) + "</upnp:albumArtURI>")
	}
	b.WriteString("<upnp:class>object.item.audioItem.musicTrack</upnp:class>")
	b.WriteString(`<res protocolInfo="http-get:*:` + it.ContentType + `:` + DLNAFeatures(it.ContentType) + `"`)
	if it.DurationMs > 0 {
		b.WriteString(` duration="` + hms(it.DurationMs) + `.000"`)
	}
	b.WriteString(">" + esc(it.URL) + "</res></item></DIDL-Lite>")
	return b.String()
}

// ---------- renderer ----------

type upnpRenderer struct {
	info  *upnpInfo
	local net.IP
	sinks string // ConnectionManager sink protocol info, lower case ("" = unknown: accept all)

	events chan Event
	quit   chan struct{}
	wake   chan struct{}
	once   sync.Once

	pollPlaying, pollIdle, startGrace time.Duration

	mu        sync.Mutex
	gapless   bool  // SetNextAVTransportURI offered and working
	cur       Item  // what was loaded or moved on to
	next      *Item // handed over with SetNextAVTransportURI
	old       *Item // what next replaced: the device may be on it already
	refused   int   // SetNextAVTransportURI failed that often in a row
	gen       int   // counts loads: a poll from before a load says nothing about it
	loadedAt  time.Time
	wantPlay  bool
	seekAt    int64 // position to seek to once the device plays (0 = none)
	state     string
	pos       int64
	dur       int64
	sentKey   string // entry and position in the last event
	sentPos   int64
	sentAt    time.Time
	goodAt    time.Time // the last answered poll
	failures  int
	polls     int
	stopping  bool
	hasVolume bool
	vol       float64
	muted     bool
}

func dialUPnP(ctx context.Context, location string) (*upnpRenderer, error) {
	info, err := fetchDescription(ctx, location)
	if err != nil {
		return nil, err
	}
	r := &upnpRenderer{info: info, events: make(chan Event, 64), quit: make(chan struct{}), wake: make(chan struct{}, 1),
		pollPlaying: upnpPollPlaying, pollIdle: upnpPollIdle, startGrace: upnpStartGrace}
	if u, err := url.Parse(info.avt.control); err == nil {
		port := u.Port()
		if port == "" {
			port = "80"
		}
		if c, err := net.Dial("udp", net.JoinHostPort(u.Hostname(), port)); err == nil { // no packet is sent
			r.local = c.LocalAddr().(*net.UDPAddr).IP
			c.Close()
		}
	}
	if info.avt.scpd != "" {
		if data, err := getXML(ctx, info.avt.scpd); err == nil {
			r.gapless = bytes.Contains(data, []byte("<name>SetNextAVTransportURI</name>"))
		}
	}
	if info.cm.control != "" {
		if out, err := soap(ctx, info.cm, "GetProtocolInfo"); err == nil {
			r.sinks = strings.ToLower(out["Sink"])
		}
	}
	go r.loop()
	return r, nil
}

func (r *upnpRenderer) Events() <-chan Event { return r.events }
func (r *upnpRenderer) LocalIP() net.IP      { return r.local }

// Ahead: one entry with SetNextAVTransportURI, else the session hands over one at a time.
func (r *upnpRenderer) Ahead() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gapless {
		return 1
	}
	return 0
}

// Plays: what the renderer lists as sink formats (all when it does not tell).
func (r *upnpRenderer) Plays(t Track) bool {
	if r.sinks == "" {
		return true
	}
	if t.Format == "flac" {
		return strings.Contains(r.sinks, "audio/flac") || strings.Contains(r.sinks, "audio/x-flac")
	}
	return strings.Contains(r.sinks, "audio/mpeg") || strings.Contains(r.sinks, "audio/mp3")
}

func (r *upnpRenderer) Close() {
	r.once.Do(func() { close(r.quit) })
}

func (r *upnpRenderer) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *upnpRenderer) avt(ctx context.Context, action string, args ...[2]string) (map[string]string, error) {
	return soap(ctx, r.info.avt, action, append([][2]string{instance}, args...)...)
}

func (r *upnpRenderer) setURI(ctx context.Context, it Item) error {
	args := [][2]string{{"CurrentURI", it.URL}, {"CurrentURIMetaData", didl(it)}}
	if _, err := r.avt(ctx, "SetAVTransportURI", args...); err != nil {
		// some renderers take a new URI only when stopped
		r.avt(ctx, "Stop")
		if _, err := r.avt(ctx, "SetAVTransportURI", args...); err != nil {
			return err
		}
	}
	return nil
}

// upnpRefusals: a renderer that refuses the next entry that often gets one entry at a time.
const upnpRefusals = 3

// setNextLocked hands over the next entry.
func (r *upnpRenderer) setNextLocked(ctx context.Context, next []Item) error {
	if !r.gapless {
		return nil
	}
	if len(next) == 0 {
		if r.next != nil {
			r.avt(ctx, "SetNextAVTransportURI", [2]string{"NextURI", ""}, [2]string{"NextURIMetaData", ""}) // not all renderers allow clearing
			r.old, r.next = r.next, nil
		}
		return nil
	}
	if r.next != nil && r.next.Key == next[0].Key {
		return nil
	}
	n := next[0]
	if _, err := r.avt(ctx, "SetNextAVTransportURI", [2]string{"NextURI", n.URL}, [2]string{"NextURIMetaData", didl(n)}); err != nil {
		if r.refused++; r.refused < upnpRefusals {
			return err
		}
		slog.Warn("cast: the renderer takes no next track, from now on one at a time", "device", r.info.name, "err", err)
		r.gapless, r.old, r.next = false, r.next, nil
		return nil
	}
	r.refused = 0
	if r.next != nil {
		r.old = r.next
	}
	r.next = &n
	return nil
}

func (r *upnpRenderer) Load(ctx context.Context, items []Item, posMs int64, play, repeatOne bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gen++
	err := r.setURI(ctx, items[0])
	var se soapError
	if err != nil && !errors.As(err, &se) { // no answer: once more
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			err = r.setURI(ctx, items[0])
		}
	}
	if err != nil {
		if errors.As(err, &se) && (se.code == "714" || se.code == "716") { // illegal MIME type, resource not found
			return trackError{err.Error()}
		}
		return err
	}
	r.cur, r.next, r.old, r.loadedAt, r.wantPlay, r.stopping = items[0], nil, nil, time.Now(), play, false
	r.state, r.pos, r.dur, r.seekAt = "LOADING", posMs, items[0].DurationMs, 0
	if posMs > 1000 {
		r.seekAt = posMs // seeking works once the device plays
	}
	r.setNextLocked(ctx, items[1:]) // refused: the session loads the next one at the end of this
	if play {
		if _, err := r.avt(ctx, "Play", [2]string{"Speed", "1"}); err != nil {
			return err
		}
	}
	r.poke()
	return nil
}

func (r *upnpRenderer) SetNext(ctx context.Context, curKey string, next []Item) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur.Key != curKey {
		return errMoved
	}
	return r.setNextLocked(ctx, next)
}

// Rejoin: the renderer still names what it plays.
func (r *upnpRenderer) Rejoin(ctx context.Context, items []Item, at int) error {
	pi, err := r.avt(ctx, "GetPositionInfo") // first, as in poll
	if err != nil {
		return err
	}
	ti, err := r.avt(ctx, "GetTransportInfo")
	if err != nil {
		return err
	}
	key := entryOf(pi["TrackURI"])
	i := slices.IndexFunc(items, func(it Item) bool { return it.Key == key })
	state := upnpStates[ti["CurrentTransportState"]]
	switch {
	case i < 0 && pi["TrackURI"] != "" && state != "IDLE":
		return goneError{msg: "taken over by another app"}
	case i < 0 || state == "IDLE":
		return goneError{msg: "stopped on the device", idle: true}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gen++
	r.cur, r.next, r.wantPlay = items[i], nil, state != "PAUSED"
	r.state, r.pos, r.dur = state, parseHMS(pi["RelTime"]), items[i].DurationMs
	if r.gapless && i+1 < len(items) {
		r.next = &items[i+1]
	}
	r.goodAt = time.Now()
	r.poke()
	return nil
}

func (r *upnpRenderer) Play(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wantPlay = true
	if r.state == "READY" { // the first start of a track loaded paused
		r.state, r.loadedAt = "LOADING", time.Now()
	}
	_, err := r.avt(ctx, "Play", [2]string{"Speed", "1"})
	r.poke()
	return err
}

func (r *upnpRenderer) Pause(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wantPlay = false
	if r.state == "READY" || r.state == "IDLE" {
		return nil // nothing plays (renderers answer Pause in STOPPED with an error)
	}
	_, err := r.avt(ctx, "Pause")
	r.poke()
	return err
}

func (r *upnpRenderer) Seek(ctx context.Context, posMs int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != "PLAYING" && r.state != "PAUSED" {
		r.seekAt = max(posMs, 1)
		return nil
	}
	_, err := r.avt(ctx, "Seek", [2]string{"Unit", "REL_TIME"}, [2]string{"Target", hms(posMs)})
	r.poke()
	return err
}

func (r *upnpRenderer) SetVolume(ctx context.Context, level *float64, muted *bool) error {
	ch := [2]string{"Channel", "Master"}
	if level != nil {
		if _, err := soap(ctx, r.info.rc, "SetVolume", instance, ch, [2]string{"DesiredVolume", strconv.Itoa(int(*level*100 + 0.5))}); err != nil {
			return err
		}
	}
	if muted == nil {
		return nil
	}
	m := "0"
	if *muted {
		m = "1"
	}
	_, err := soap(ctx, r.info.rc, "SetMute", instance, ch, [2]string{"DesiredMute", m})
	return err
}

func (r *upnpRenderer) Poll(ctx context.Context) error {
	r.poke()
	return nil
}

func (r *upnpRenderer) Stop(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopping = true
	_, err := r.avt(ctx, "Stop")
	return err
}

func (r *upnpRenderer) loop() {
	defer close(r.events)
	for {
		r.mu.Lock()
		every := r.pollIdle
		if r.state == "PLAYING" || r.state == "BUFFERING" || r.state == "LOADING" {
			every = r.pollPlaying
		}
		r.mu.Unlock()
		select {
		case <-r.quit:
			return
		case <-r.wake:
		case <-time.After(every):
		}
		ev, ok := r.poll()
		if !ok {
			continue
		}
		select {
		case r.events <- ev:
		case <-r.quit:
			return
		}
		if ev.Gone || ev.Lost {
			<-r.quit
			return
		}
	}
}

var upnpStates = map[string]string{
	"PLAYING": "PLAYING", "PAUSED_PLAYBACK": "PAUSED", "PAUSED_RECORDING": "PAUSED",
	"TRANSITIONING": "BUFFERING", "STOPPED": "IDLE", "NO_MEDIA_PRESENT": "IDLE",
}

// poll reads the transport state and position and turns changes into an event.
func (r *upnpRenderer) poll() (Event, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	r.mu.Lock()
	gen := r.gen
	r.mu.Unlock()
	// the position first: a track that ends between the two answers then counts as stopped where it
	// was. The other way round it would be playing at 0:00, and the stop looks like one on the device.
	pi, err := r.avt(ctx, "GetPositionInfo")
	var ti map[string]string
	if err == nil {
		ti, err = r.avt(ctx, "GetTransportInfo")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		if r.failures++; r.failures >= 5 {
			return Event{Lost: true, Err: "upnp: " + err.Error()}, true
		}
		return Event{}, false
	}
	if gen != r.gen || r.cur.Key == "" {
		return Event{}, false // about what played before the load
	}
	r.failures = 0
	r.polls++
	var ev Event
	if r.info.rc.control != "" && (r.polls == 1 || r.polls%5 == 0) {
		if v, err := soap(ctx, r.info.rc, "GetVolume", instance, [2]string{"Channel", "Master"}); err == nil {
			if n, err := strconv.Atoi(v["CurrentVolume"]); err == nil {
				muted := false
				if m, err := soap(ctx, r.info.rc, "GetMute", instance, [2]string{"Channel", "Master"}); err == nil {
					muted = m["CurrentMute"] == "1" || strings.EqualFold(m["CurrentMute"], "true")
				}
				vol := float64(n) / 100
				if !r.hasVolume || vol != r.vol || muted != r.muted {
					r.hasVolume, r.vol, r.muted = true, vol, muted
					ev.HasVolume, ev.Volume, ev.Muted = true, vol, muted
				}
			}
		}
	}

	// which entry: the URI the device reports, or the next one it moved on to
	uri := pi["TrackURI"]
	if r.next != nil && uri != "" && (uri == r.next.URL || entryOf(uri) == r.next.Key) {
		r.cur, r.next = *r.next, nil // moved on (some renderers report the URI slightly rewritten)
		r.seekAt = 0
	} else if r.old != nil && uri != "" && entryOf(uri) == r.old.Key {
		r.cur, r.old = *r.old, nil // on the entry the next one was to replace
	}
	if k := entryOf(uri); k != "" && k != r.cur.Key && time.Since(r.loadedAt) < 5*time.Second {
		return Event{}, false // still on what played before the load
	}
	if uri != "" && uri != r.cur.URL && uidOf(uri) == "" && !strings.Contains(uri, "/api/stream/") {
		return Event{Gone: true, Err: "taken over by another app"}, true
	}

	state := upnpStates[ti["CurrentTransportState"]]
	if ti["CurrentTransportStatus"] == "ERROR_OCCURRED" {
		state = "IDLE"
	}
	prev := r.state
	pos, dur := parseHMS(pi["RelTime"]), parseHMS(pi["TrackDuration"])
	if dur <= 0 {
		dur = r.cur.DurationMs
	}
	if (prev == "LOADING" || prev == "READY") && state == "IDLE" && ti["CurrentTransportStatus"] != "ERROR_OCCURRED" {
		if !r.wantPlay { // loaded to start paused: shown as paused until Play
			if prev == "READY" {
				return ev, ev.HasVolume
			}
			r.state, r.sentKey, r.sentPos, r.sentAt = "READY", r.cur.Key, r.pos, time.Now()
			ev.Key, ev.State, ev.HasPosition, ev.PositionMs, ev.DurationMs = r.cur.Key, "PAUSED", true, r.pos, r.cur.DurationMs
			return ev, true
		}
		// not started yet; a track that never starts failed
		if time.Since(r.loadedAt) < r.startGrace {
			return ev, ev.HasVolume
		}
		r.state = "IDLE"
		ev.Key, ev.State, ev.IdleReason, ev.Empty = r.cur.Key, "IDLE", "ERROR", true
		return ev, true
	}
	if state == "" {
		return ev, ev.HasVolume
	}
	if state == "PLAYING" && r.seekAt > 0 {
		r.avt(ctx, "Seek", [2]string{"Unit", "REL_TIME"}, [2]string{"Target", hms(r.seekAt)})
		pos, r.seekAt = r.seekAt, 0
	}
	ev.Key, ev.DurationMs, ev.Empty = r.cur.Key, dur, r.next == nil
	changed := state != prev || ev.Key != r.sentKey
	if state == "IDLE" && prev != "IDLE" {
		switch {
		case ti["CurrentTransportStatus"] == "ERROR_OCCURRED":
			ev.IdleReason = "ERROR"
		case r.stopping:
			ev.IdleReason = "CANCELLED"
		case prev == "PLAYING" || prev == "BUFFERING":
			// stopped at the end, or stopped on the device in the middle
			if r.atEnd(prev == "PLAYING") {
				ev.IdleReason = "FINISHED"
			} else {
				ev.IdleReason = "CANCELLED"
			}
		}
		if ev.IdleReason == "FINISHED" {
			pos = r.dur
		}
	}
	r.goodAt = time.Now()
	r.state, r.dur = state, dur
	if state != "IDLE" {
		r.pos = pos
	}
	// position: on changes, when it jumped (seek on the device), else every 15 s
	expected := r.sentPos
	if prev == "PLAYING" {
		expected += time.Since(r.sentAt).Milliseconds()
	}
	if changed || abs64(pos-expected) > 2500 || time.Since(r.sentAt) > 15*time.Second {
		ev.HasPosition, ev.PositionMs = true, pos
		r.sentKey, r.sentPos, r.sentAt = ev.Key, pos, time.Now()
		changed = true
	}
	ev.State = state
	return ev, changed || ev.HasVolume
}

// atEnd: a renderer that stopped came to the end of the track. The last position is from the poll
// before, and the length some renderers tell is off by some seconds (MP3 with a variable bit rate).
func (r *upnpRenderer) atEnd(playing bool) bool {
	dur := r.dur
	if d := r.cur.DurationMs; d > 0 && (dur <= 0 || d < dur) {
		dur = d
	}
	if dur <= 0 {
		return true
	}
	pos := r.pos
	if playing && !r.goodAt.IsZero() {
		pos += time.Since(r.goodAt).Milliseconds()
	}
	return pos >= dur-min(max(5000, dur/20), 20000)
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
