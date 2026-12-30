package cast

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"plainaudiofs/internal/config"
)

func TestSSDPLocation(t *testing.T) {
	ok := "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nLOCATION: http://192.168.1.60:60006/upnp/desc/aios_device/aios_device.xml\r\n" +
		"ST: urn:schemas-upnp-org:device:MediaRenderer:1\r\nUSN: uuid:abc::urn:schemas-upnp-org:device:MediaRenderer:1\r\n\r\n"
	from := netip.MustParseAddr("192.168.1.60")
	if loc := ssdpLocation([]byte(ok), netip.MustParseAddr("::ffff:192.168.1.60")); loc != "http://192.168.1.60:60006/upnp/desc/aios_device/aios_device.xml" {
		t.Fatalf("got %q", loc)
	}
	for _, bad := range []string{
		strings.Replace(ok, "MediaRenderer", "MediaServer", 2),
		strings.Replace(ok, "http://192", "file://192", 1),
		"NOTIFY * HTTP/1.1\r\n\r\n",
		"garbage",
		strings.Replace(ok, "192.168.1.60", "127.0.0.1", 1), // not the device that answered
		strings.Replace(ok, "192.168.1.60", "nas.lan", 1),
	} {
		if loc := ssdpLocation([]byte(bad), from); loc != "" {
			t.Errorf("accepted %q", bad)
		}
	}
}

const denonDescription = `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
 <URLBase>http://192.168.1.61:60006/</URLBase>
 <device>
  <deviceType>urn:schemas-denon-com:device:AiosDevice:1</deviceType>
  <friendlyName>Wohnzimmer AVR</friendlyName>
  <deviceList><device>
   <deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
   <friendlyName>Wohnzimmer</friendlyName><manufacturer>Denon</manufacturer><modelName>AVR-X2700H</modelName>
   <UDN>uuid:5F9EC1B3-ABCD</UDN>
   <serviceList>
    <service><serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType><SCPDURL>/upnp/scpd/AVTransport.xml</SCPDURL><controlURL>upnp/control/AVTransport</controlURL></service>
    <service><serviceType>urn:schemas-upnp-org:service:RenderingControl:1</serviceType><SCPDURL>/rc.xml</SCPDURL><controlURL>/upnp/control/RenderingControl</controlURL></service>
    <service><serviceType>urn:schemas-upnp-org:service:ConnectionManager:1</serviceType><SCPDURL>/cm.xml</SCPDURL><controlURL>/upnp/control/ConnectionManager</controlURL></service>
   </serviceList>
  </device></deviceList>
 </device>
</root>`

func TestParseDescription(t *testing.T) {
	info, err := parseDescription("http://192.168.1.61:60006/upnp/desc/aios_device.xml", []byte(denonDescription))
	if err != nil {
		t.Fatal(err)
	}
	if info.name != "Wohnzimmer" || info.model != "AVR-X2700H" || info.avt.control != "http://192.168.1.61:60006/upnp/control/AVTransport" ||
		info.rc.control != "http://192.168.1.61:60006/upnp/control/RenderingControl" || info.avt.typ != "urn:schemas-upnp-org:service:AVTransport:1" {
		t.Fatalf("%+v", info)
	}
	if d := info.device(); d.ID != "upnp-5f9ec1b3-abcd" || d.Kind != "upnp" || d.Name != "Wohnzimmer" {
		t.Fatalf("device %+v", d)
	}
	if _, err := parseDescription("http://x/", []byte(`<root><device><friendlyName>printer</friendlyName></device></root>`)); err == nil {
		t.Error("a device without AVTransport accepted")
	}
	// control only on the device itself
	for _, c := range [][2]string{
		{">upnp/control/AVTransport<", ">http://127.0.0.1:8123/api<"},
		{">upnp/control/AVTransport<", ">file:///etc/passwd<"},
	} {
		if info, err := parseDescription("http://192.168.1.61:60006/d.xml", []byte(strings.Replace(denonDescription, c[0], c[1], 1))); err == nil {
			t.Errorf("accepted control URL %s", info.avt.control)
		}
	}
	info, err = parseDescription("http://192.168.1.61:60006/d.xml", []byte(strings.Replace(denonDescription, "<URLBase>http://192.168.1.61:", "<URLBase>http://127.0.0.1:", 1)))
	if err != nil || info.rc.control != "http://192.168.1.61:60006/upnp/control/RenderingControl" {
		t.Errorf("foreign URLBase: %v %+v", err, info)
	}
}

func TestUPnPNoRedirect(t *testing.T) {
	hit := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		io.WriteString(w, denonDescription)
	}))
	defer other.Close()
	dev := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer dev.Close()
	if _, err := fetchDescription(context.Background(), dev.URL); err == nil || hit {
		t.Fatalf("redirect followed: %v %v", err, hit)
	}
}

func TestUPnPHelpers(t *testing.T) {
	if v := hms(3723500); v != "1:02:03" {
		t.Errorf("hms: %q", v)
	}
	for in, want := range map[string]int64{"1:02:03": 3723000, "0:00:05.250": 5250, "NOT_IMPLEMENTED": 0, "": 0} {
		if got := parseHMS(in); got != want {
			t.Errorf("parseHMS(%q) = %d, want %d", in, got, want)
		}
	}
	d := didl(Item{UID: "u1", URL: "http://x/api/stream/1?st=a&q=u1.1", ContentType: "audio/mpeg", Title: "Tom & Jerry <live>", DurationMs: 61000})
	for _, want := range []string{"Tom &amp; Jerry &lt;live&gt;", "?st=a&amp;q=u1.1</res>", `duration="0:01:01.000"`, "DLNA.ORG_PN=MP3;DLNA.ORG_OP=01"} {
		if !strings.Contains(d, want) {
			t.Errorf("didl lacks %q: %s", want, d)
		}
	}
	vals := soapValues([]byte(`<s:Envelope><s:Body><s:Fault><detail><UPnPError><errorCode>701</errorCode><errorDescription>Transition not available</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`))
	if vals["errorCode"] != "701" || vals["errorDescription"] != "Transition not available" {
		t.Fatalf("fault: %v", vals)
	}
}

// ---------- a fake UPnP renderer ----------

type fakeUPnP struct {
	t       *testing.T
	srv     *httptest.Server
	gapless bool
	sinks   string

	mu         sync.Mutex
	state      string
	cur, next  string
	pos        int64
	vol        int
	refusePlay bool
	refuseNext int  // SetNextAVTransportURI fails so many times
	down       bool // no answers
	endsAfter  bool // the track ends right after the next status answer
	calls      []string
}

func newFakeUPnP(t *testing.T, gapless bool, sinks string) *fakeUPnP {
	f := &fakeUPnP{t: t, gapless: gapless, sinks: sinks, state: "NO_MEDIA_PRESENT", vol: 30}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /desc.xml", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device>
<deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType><friendlyName>Kodi (htpc)</friendlyName>
<modelName>Kodi</modelName><UDN>uuid:kodi-1</UDN><serviceList>
<service><serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType><SCPDURL>/avt.xml</SCPDURL><controlURL>/avt</controlURL></service>
<service><serviceType>urn:schemas-upnp-org:service:RenderingControl:1</serviceType><SCPDURL>/rc.xml</SCPDURL><controlURL>/rc</controlURL></service>
<service><serviceType>urn:schemas-upnp-org:service:ConnectionManager:1</serviceType><SCPDURL>/cm.xml</SCPDURL><controlURL>/cm</controlURL></service>
</serviceList></device></root>`)
	})
	mux.HandleFunc("GET /avt.xml", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<scpd><actionList><action><name>SetAVTransportURI</name></action>`)
		if f.gapless {
			io.WriteString(w, `<action><name>SetNextAVTransportURI</name></action>`)
		}
		io.WriteString(w, `</actionList></scpd>`)
	})
	mux.HandleFunc("POST /{svc}", f.control)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeUPnP) control(w http.ResponseWriter, r *http.Request) {
	action := r.Header.Get("SOAPAction")
	action = strings.Trim(action[strings.IndexByte(action, '#')+1:], `"`)
	body, _ := io.ReadAll(r.Body)
	in := soapValues(body)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		w.WriteHeader(503)
		return
	}
	if action == "SetNextAVTransportURI" && f.refuseNext > 0 {
		f.refuseNext--
		w.WriteHeader(500)
		return
	}
	if !strings.HasPrefix(action, "Get") {
		f.calls = append(f.calls, action)
	}
	var out [][2]string
	switch action {
	case "SetAVTransportURI":
		f.cur, f.next, f.state, f.pos = in["CurrentURI"], "", "STOPPED", 0
	case "SetNextAVTransportURI":
		if !f.gapless {
			w.WriteHeader(500)
			io.WriteString(w, `<Envelope><Body><Fault><detail><UPnPError><errorCode>401</errorCode><errorDescription>Invalid Action</errorDescription></UPnPError></detail></Fault></Body></Envelope>`)
			return
		}
		f.next = in["NextURI"]
	case "Play":
		if !f.refusePlay {
			f.state = "PLAYING"
		}
	case "Pause":
		f.state = "PAUSED_PLAYBACK"
	case "Stop":
		f.state = "STOPPED"
	case "Seek":
		f.pos = parseHMS(in["Target"])
	case "GetTransportInfo":
		out = [][2]string{{"CurrentTransportState", f.state}, {"CurrentTransportStatus", "OK"}, {"CurrentSpeed", "1"}}
	case "GetPositionInfo":
		out = [][2]string{{"Track", "1"}, {"TrackDuration", "0:03:20"}, {"TrackURI", f.cur}, {"RelTime", hms(f.pos)}}
	case "GetVolume":
		out = [][2]string{{"CurrentVolume", strconv.Itoa(f.vol)}}
	case "SetVolume":
		f.vol, _ = strconv.Atoi(in["DesiredVolume"])
	case "GetMute":
		out = [][2]string{{"CurrentMute", "0"}}
	case "SetMute":
	case "GetProtocolInfo":
		out = [][2]string{{"Source", ""}, {"Sink", f.sinks}}
	default:
		w.WriteHeader(500)
		io.WriteString(w, `<Envelope><Body><Fault><detail><UPnPError><errorCode>401</errorCode></UPnPError></detail></Fault></Body></Envelope>`)
		return
	}
	var b strings.Builder
	b.WriteString(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:` + action + `Response xmlns:u="x">`)
	for _, kv := range out {
		b.WriteString("<" + kv[0] + ">" + strings.ReplaceAll(kv[1], "&", "&amp;") + "</" + kv[0] + ">")
	}
	b.WriteString(`</u:` + action + `Response></s:Body></s:Envelope>`)
	io.WriteString(w, b.String())
	if f.endsAfter && (action == "GetTransportInfo" || action == "GetPositionInfo") {
		f.endsAfter, f.state, f.pos = false, "STOPPED", 0
	}
}

// finish: the current track ends. A gapless renderer goes on to the next URI, else it stops.
func (f *fakeUPnP) finish() {
	f.mu.Lock()
	if f.next != "" {
		f.cur, f.next, f.pos = f.next, "", 0
		f.mu.Unlock()
		return
	}
	f.pos = 199000 // near the end, seen by a poll, then stopped
	f.mu.Unlock()
	time.Sleep(4 * upnpPollPlaying)
	f.mu.Lock()
	f.state, f.pos = "STOPPED", 0
	f.mu.Unlock()
}

func (f *fakeUPnP) get() (state, cur, next string, vol int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state, uidOf(f.cur), uidOf(f.next), f.vol
}

type statusLog struct {
	mu   sync.Mutex
	list []Status
}

func (l *statusLog) add(s Status) { l.mu.Lock(); l.list = append(l.list, s); l.mu.Unlock() }
func (l *statusLog) last() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.list) == 0 {
		return Status{}
	}
	return l.list[len(l.list)-1]
}

func TestUPnPGapless(t *testing.T) {
	f := newFakeUPnP(t, true, "http-get:*:audio/mpeg:*,http-get:*:audio/L16:*")
	var log statusLog
	m := New(Options{BaseURL: "http://pafs.test:8080", Static: []config.CastDevice{{Name: "kodi", Addr: f.srv.URL + "/desc.xml"}}}, &fakeLib{}, log.add, nil)
	t.Cleanup(func() { m.Stop(context.Background(), m.Devices()[0].ID) })
	devs := m.Devices()
	if len(devs) != 1 || devs[0].Kind != "upnp" {
		t.Fatalf("devices %+v", devs)
	}
	dev := devs[0].ID
	ctx := context.Background()
	q := Queue{Items: []Entry{{"u1", 1}, {"u2", 2}, {"u3", 3}, {"u4", 4}}, Current: "u1", Playing: true}
	if err := m.SetQueue(ctx, dev, User{ID: 1, Name: "anna"}, q); err != nil {
		t.Fatal(err)
	}
	if st, cur, next, _ := f.get(); st != "PLAYING" || cur != "u1" || next != "u2" {
		t.Fatalf("after load: %s %s %s", st, cur, next)
	}
	eventually(t, "playing", func() bool { return log.last().State == "playing" && log.last().UID == "u1" })

	// the renderer moves on by itself; u3 (FLAC, not in the sink list) is left out
	f.finish()
	eventually(t, "u2", func() bool { return log.last().UID == "u2" })
	eventually(t, "next u4", func() bool { _, _, next, _ := f.get(); return next == "u4" })

	if err := m.Control(ctx, dev, Command{Action: "pause"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "paused", func() bool { return log.last().State == "paused" })
	v := 0.55
	if err := m.Control(ctx, dev, Command{Action: "volume", Volume: &v}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, vol := f.get(); vol != 55 {
		t.Fatalf("volume %d", vol)
	}
	if err := m.Control(ctx, dev, Command{Action: "seek", PositionMs: 61000}); err != nil {
		t.Fatal(err)
	}
	st, err := m.Stop(ctx, dev)
	if err != nil || st.UID != "u2" {
		t.Fatalf("stop: %+v %v", st, err)
	}
	if s, _, _, _ := f.get(); s != "STOPPED" {
		t.Fatalf("device %s after stop", s)
	}
	f.mu.Lock()
	calls := strings.Join(f.calls, " ")
	f.mu.Unlock()
	if strings.Count(calls, "SetAVTransportURI") != 1 || !strings.Contains(calls, "Seek") {
		t.Fatalf("calls: %s", calls)
	}
}

func TestUPnPOneAtATime(t *testing.T) {
	f := newFakeUPnP(t, false, "") // no SetNextAVTransportURI, formats not told
	var log statusLog
	m := New(Options{BaseURL: "http://pafs.test:8080", Static: []config.CastDevice{{Name: "tv", Addr: f.srv.URL + "/desc.xml"}}}, &fakeLib{}, log.add, nil)
	dev := m.Devices()[0].ID
	ctx := context.Background()
	q := Queue{Items: []Entry{{"a", 1}, {"b", 3}}, Current: "a", Playing: false, PositionMs: 30000}
	if err := m.SetQueue(ctx, dev, User{ID: 1, Name: "anna"}, q); err != nil {
		t.Fatal(err)
	}
	eventually(t, "paused start", func() bool { return log.last().State == "paused" && log.last().UID == "a" })
	if err := m.Control(ctx, dev, Command{Action: "play"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "playing from 0:30", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.state == "PLAYING" && f.pos == 30000
	})
	eventually(t, "playing", func() bool { return log.last().State == "playing" })
	// the end: pafs loads the next entry itself (any format: the device did not list them)
	f.finish()
	eventually(t, "b loaded", func() bool { s, cur, _, _ := f.get(); return cur == "b" && s == "PLAYING" })
	eventually(t, "status b", func() bool { return log.last().UID == "b" && log.last().State == "playing" })
	m.Stop(ctx, dev)
}

// A poll is two requests: a track that ends between them has ended, it was not stopped on the device.
func TestUPnPEndsWithinPoll(t *testing.T) {
	f := newFakeUPnP(t, false, "")
	var log statusLog
	m := New(Options{BaseURL: "http://pafs.test:8080", Static: []config.CastDevice{{Name: "tv", Addr: f.srv.URL + "/desc.xml"}}}, &fakeLib{}, log.add, nil)
	dev := m.Devices()[0].ID
	ctx := context.Background()
	q := Queue{Items: []Entry{{"a", 1}, {"b", 2}, {"c", 1}, {"d", 2}, {"e", 1}}, Current: "a", Playing: true}
	if err := m.SetQueue(ctx, dev, User{ID: 1, Name: "anna"}, q); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Stop(ctx, dev) })
	for i, uid := range []string{"a", "b", "c", "d"} {
		eventually(t, uid+" playing", func() bool { return log.last().UID == uid && log.last().State == "playing" })
		f.mu.Lock()
		f.pos = 199000
		f.mu.Unlock()
		eventually(t, uid+" near its end", func() bool { return log.last().PositionMs >= 199000 })
		f.mu.Lock()
		f.endsAfter = true
		f.mu.Unlock()
		next := q.Items[i+1].UID
		eventually(t, next+" loaded", func() bool { s, cur, _, _ := f.get(); return cur == next && s == "PLAYING" })
	}
}

func TestUPnPTrackFails(t *testing.T) {
	f := newFakeUPnP(t, false, "")
	f.refusePlay = true // the device never starts (URL unreachable, format refused)
	var log statusLog
	m := New(Options{BaseURL: "http://pafs.test:8080", Static: []config.CastDevice{{Name: "tv", Addr: f.srv.URL + "/desc.xml"}}}, &fakeLib{}, log.add, nil)
	dev := m.Devices()[0].ID
	q := Queue{Items: []Entry{{"a", 1}, {"b", 2}}, Current: "a", Playing: true}
	if err := m.SetQueue(context.Background(), dev, User{ID: 1, Name: "anna"}, q); err != nil {
		t.Fatal(err)
	}
	eventually(t, "skipped to b", func() bool { _, cur, _, _ := f.get(); return cur == "b" })
	m.Stop(context.Background(), dev)
}
