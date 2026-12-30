package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// The server settings page of the admin: every setting with its value and where the value comes
// from. The ones marked Live can be changed there; the change is kept in the database
// (server_settings) and wins over the environment variable. The others (database, addresses,
// paths, login, devices) stay environment only: they are read once at start.

// When a changed setting takes effect.
const (
	AtOnce   = "now"
	NextScan = "next scan"
	NextRun  = "next run" // the next ai analysis run
)

// Setting is one entry of the list. Live is "" for settings that are only shown.
type Setting struct {
	Key    string `json:"key"` // the variable name without PAFS_
	Group  string `json:"group"`
	Help   string `json:"help"`
	Value  string `json:"value"`
	Secret bool   `json:"secret,omitempty"` // shown as set / not set
	Live   string `json:"live,omitempty"`   // AtOnce, NextScan or "" (environment only)
	Source string `json:"source"`           // default, env, ui
	Kind   string `json:"kind"`             // text, int, bool, duration, list
	// Details explains the setting at length (shown on hover); Test: an API key with a test button
	Details string `json:"details,omitempty"`
	Test    bool   `json:"test,omitempty"`
}

type def struct {
	key, group, help string
	secret           bool
	live             string
	kind             string
	get              func(*Config) string
	set              func(*Config, string) error
}

func dur(d time.Duration) string {
	if d == 0 {
		return "0"
	}
	return d.String()
}

func parseDur(key string, min time.Duration) func(string) (time.Duration, error) {
	return func(v string) (time.Duration, error) {
		v = strings.TrimSpace(v)
		if v == "0" || v == "" {
			return 0, nil
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 || (d > 0 && d < min) {
			return 0, fmt.Errorf("%s: a duration like 6h, 30m or 0 (at least %s)", key, min)
		}
		return d, nil
	}
}

func parseInt(key string, min, max int) func(string) (int, error) {
	return func(v string) (int, error) {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < min || n > max {
			return 0, fmt.Errorf("%s: a whole number from %d to %d", key, min, max)
		}
		return n, nil
	}
}

func intDef(key, group, help, live string, min, max int, f func(*Config) *int) def {
	p := parseInt(key, min, max)
	return def{key: key, group: group, help: help, live: live, kind: "int",
		get: func(c *Config) string { return strconv.Itoa(*f(c)) },
		set: func(c *Config, v string) error {
			n, err := p(v)
			if err == nil {
				*f(c) = n
			}
			return err
		}}
}

func durDef(key, group, help, live string, min time.Duration, f func(*Config) *time.Duration) def {
	p := parseDur(key, min)
	return def{key: key, group: group, help: help, live: live, kind: "duration",
		get: func(c *Config) string { return dur(*f(c)) },
		set: func(c *Config, v string) error {
			d, err := p(v)
			if err == nil {
				*f(c) = d
			}
			return err
		}}
}

func boolDef(key, group, help, live string, f func(*Config) *bool) def {
	return def{key: key, group: group, help: help, live: live, kind: "bool",
		get: func(c *Config) string { return strconv.FormatBool(*f(c)) },
		set: func(c *Config, v string) error {
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return fmt.Errorf("%s: true or false", key)
			}
			*f(c) = b
			return nil
		}}
}

func textDef(key, group, help, live string, secret bool, f func(*Config) *string) def {
	return def{key: key, group: group, help: help, live: live, secret: secret, kind: "text",
		get: func(c *Config) string { return *f(c) },
		set: func(c *Config, v string) error { *f(c) = strings.TrimSpace(v); return nil }}
}

// shown only
func show(key, group, help string, get func(*Config) string) def {
	return def{key: key, group: group, help: help, kind: "text", get: get}
}

func secretShow(key, group, help string, get func(*Config) string) def {
	return def{key: key, group: group, help: help, kind: "text", secret: true, get: get}
}

// noPassword shows where the database is, without the password. The DSN is a URL or key=value pairs,
// and the password can be in more than one place, so only the harmless parts are put together anew.
func noPassword(dsn string) string {
	c, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return "set (not readable)"
	}
	return fmt.Sprintf("postgres://%s:xxxxx@%s/%s", c.User, net.JoinHostPort(c.Host, strconv.Itoa(int(c.Port))), c.Database)
}

var defs = []def{
	// downloads
	intDef("DOWNLOAD_MB_PER_SEC", "downloads", "read rate of a download from the share in MB/s, 0 = unlimited", AtOnce, 0, 1000, func(c *Config) *int { return &c.DownloadMBPerSec }),
	intDef("DOWNLOAD_MAX_TRACKS", "downloads", "tracks per user and hour before the ban, 0 = no limit", AtOnce, 0, 100000, func(c *Config) *int { return &c.DownloadMaxTracks }),
	intDef("DOWNLOAD_MAX_RELEASES", "downloads", "releases per user and hour before the ban, 0 = no limit", AtOnce, 0, 10000, func(c *Config) *int { return &c.DownloadMaxReleases }),
	intDef("DOWNLOAD_MAX_GB", "downloads", "GB per user and day before the ban, 0 = no limit", AtOnce, 0, 100000, func(c *Config) *int { return &c.DownloadMaxGB }),
	durDef("DOWNLOAD_BAN", "downloads", "how long a user who went past a limit cannot download, 0 = no ban", AtOnce, time.Minute, func(c *Config) *time.Duration { return &c.DownloadBan }),

	// covers and facts
	{key: "COVER_ONLINE", group: "covers and facts", help: "online cover search: true (all), false, or sources in order: " + strings.Join(CoverSourceNames, ","),
		live: AtOnce, kind: "list",
		get: func(c *Config) string {
			if len(c.CoverSources) == 0 {
				return "false"
			}
			return strings.Join(c.CoverSources, ",")
		},
		set: func(c *Config, v string) error {
			s, err := coverSources(v)
			if err == nil {
				c.CoverSources = s
			}
			return err
		}},
	textDef("COVER_DISCOGS_TOKEN", "covers and facts", "Discogs personal access token; empty = Discogs is skipped", AtOnce, true, func(c *Config) *string { return &c.CoverDiscogsToken }),
	boolDef("INFO_ONLINE", "covers and facts", "facts about album, artist and label, label logos (MusicBrainz, Wikipedia, Discogs)", AtOnce, func(c *Config) *bool { return &c.InfoOnline }),
	textDef("LASTFM_KEY", "covers and facts", "Last.fm API key for intros Wikipedia has none of; empty = not asked", AtOnce, true, func(c *Config) *string { return &c.InfoLastFMKey }),

	// scan
	durDef("SCAN_INTERVAL_QUICK", "scan", "quick scan every …, 0 = off", AtOnce, 10*time.Minute, func(c *Config) *time.Duration { return &c.ScanIntervalQuick }),
	durDef("SCAN_INTERVAL_FULL", "scan", "full scan every …, 0 = off", AtOnce, time.Hour, func(c *Config) *time.Duration { return &c.ScanIntervalFull }),
	intDef("SCAN_MAX_FILES_PER_SEC", "scan", "tag reads per second, 0 = unlimited (protects weak shares)", NextScan, 0, 10000, func(c *Config) *int { return &c.MaxFilesPerSec }),
	durDef("SCAN_IO_TIMEOUT", "scan", "time limit of one file or dir access (also covers, nfo, downloads)", AtOnce, 5*time.Second, func(c *Config) *time.Duration { return &c.IOTimeout }),
	intDef("SCAN_MAX_HUNG", "scan", "the scan stops after this many timeouts, 0 = never", NextScan, 0, 1000, func(c *Config) *int { return &c.MaxHung }),
	intDef("SCAN_DIR_CONCURRENCY", "scan", "parallel dir reads", NextScan, 1, 256, func(c *Config) *int { return &c.DirConcurrency }),
	intDef("SCAN_TAG_WORKERS", "scan", "parallel tag readers", NextScan, 1, 256, func(c *Config) *int { return &c.TagWorkers }),
	show("SCAN_ON_START", "scan", "scan when the server starts: off, quick or full", func(c *Config) string { return c.ScanOnStart }),
	show("SCAN_BATCH_SIZE", "scan", "tracks per database transaction", func(c *Config) string { return strconv.Itoa(c.BatchSize) }),
	show("SCAN_PREFETCH", "scan", "read the tag regions with a few large reads", func(c *Config) string { return strconv.FormatBool(c.Prefetch) }),
	show("HIDE_DIRS", "scan", "dirs hidden by name (regex)", func(c *Config) string {
		if c.HideDirs == nil {
			return ""
		}
		return c.HideDirs.String()
	}),
	show("FOLLOW_SYMLINKS", "scan", "follow symlinks (junctions always)", func(c *Config) string { return strconv.FormatBool(c.FollowSymlinks) }),
	show("SORT_ARTICLES", "scan", "articles ignored when sorting", func(c *Config) string { return strings.Join(c.SortArticles, ",") }),
	show("LABEL_ALIASES", "scan", "label alias file", func(c *Config) string { return c.LabelAliases }),

	// server (environment only: read at start)
	secretShow("DATABASE_URL", "server", "PostgreSQL DSN", func(c *Config) string { return noPassword(c.DatabaseURL) }),
	show("LISTEN_ADDR", "server", "listen address", func(c *Config) string { return c.ListenAddr }),
	show("MUSIC_DIR", "server", "music dir for the first libraries", func(c *Config) string { return c.MusicDir }),
	show("CACHE_DIR", "server", "covers, thumbnails, nfo cache", func(c *Config) string { return c.CacheDir }),
	show("AUTH_MODE", "server", "users or none", func(c *Config) string { return c.AuthMode }),
	show("SESSION_TTL", "server", "session lifetime", func(c *Config) string { return dur(c.SessionTTL) }),
	show("SECURE_COOKIES", "server", "force secure cookies", func(c *Config) string { return strconv.FormatBool(c.SecureCookies) }),
	show("TRUSTED_PROXIES", "server", "reverse proxies whose X-Forwarded-For counts", func(c *Config) string {
		var s []string
		for _, p := range c.TrustedProxies {
			s = append(s, p.String())
		}
		return strings.Join(s, ",")
	}),
	show("ALLOWED_HOSTS", "server", "host names accepted without login (AUTH_MODE=none)", func(c *Config) string { return strings.Join(c.AllowedHosts, ",") }),
	show("ADMIN_USER", "server", "first admin while no users exist", func(c *Config) string { return c.AdminUser }),
	secretShow("ADMIN_PASSWORD", "server", "password of that first admin", func(c *Config) string { return c.AdminPassword }),
	intDef("SUBSONIC_ARTISTS_MIN_RELEASES", "server", "the artist lists of the Subsonic apps (getArtists, search3 without words) hold only artists with at least this many releases; 1 = all. For apps that cannot cope with a very large artist list", AtOnce, 1, 1000, func(c *Config) *int { return &c.SubsonicArtistMin }),
	boolDef("SUBSONIC_LOG", "server", "log every call of the Subsonic apps to the server log: method, app, parameters (no credentials) - to see what an app uses", AtOnce, func(c *Config) *bool { return &c.SubsonicLog }),
	show("SOURCE_URL", "server", "source link in system & statistics", func(c *Config) string { return c.SourceURL }),

	// playback, devices, ai
	show("FFMPEG", "playback", "ffmpeg for transcoding", func(c *Config) string { return c.FFmpeg }),
	show("TRANSCODE_MAX", "playback", "ffmpeg processes at the same time", func(c *Config) string { return strconv.Itoa(c.TranscodeMax) }),
	show("CAST", "playback", "casting to Cast and DLNA devices", func(c *Config) string { return strconv.FormatBool(c.Cast) }),
	show("CAST_UPNP", "playback", "also UPnP / DLNA renderers", func(c *Config) string { return strconv.FormatBool(c.CastUPnP) }),
	show("CAST_BASE_URL", "playback", "URL the devices fetch the audio from", func(c *Config) string { return c.CastBaseURL }),
	show("CAST_CLIENTS", "playback", "clients that see the devices of the server's network", func(c *Config) string {
		var s []string
		for _, p := range c.CastClients {
			s = append(s, p.String())
		}
		if len(s) == 0 {
			return "private networks"
		}
		return strings.Join(s, ",")
	}),
	show("CAST_DEVICES", "playback", "devices at fixed addresses", func(c *Config) string {
		var s []string
		for _, d := range c.CastDevices {
			s = append(s, d.Name+"="+d.Addr)
		}
		return strings.Join(s, ";")
	}),
	show("EMBED_URL", "ai search", "embedder service; empty = ai search off", func(c *Config) string { return c.EmbedURL }),
	boolDef("EMBED_AUTO", "ai search", "analyse the tracks without a vector by itself, in the allowed hours (the start / stop of settings > ai search)", AtOnce, func(c *Config) *bool { return &c.EmbedAuto }),
	{key: "EMBED_PER_SEC", group: "ai search", help: "audio excerpts read per second while analysing (the brake for the share)", live: NextRun, kind: "text",
		get: func(c *Config) string { return strconv.FormatFloat(c.EmbedPerSec, 'f', -1, 64) },
		set: func(c *Config, v string) error {
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || f < 0.05 || f > 50 {
				return fmt.Errorf("EMBED_PER_SEC: a number from 0.05 to 50, e.g. 2 or 0.5")
			}
			c.EmbedPerSec = f
			return nil
		}},
	{key: "EMBED_HOURS", group: "ai search", help: "hours the analysis may read from the shares, e.g. 1-7 (01:00-06:59); empty = any time", live: NextRun, kind: "text",
		get: func(c *Config) string { return c.EmbedHours },
		set: func(c *Config, v string) error {
			v = strings.TrimSpace(v)
			if err := checkHours(v); err != nil {
				return err
			}
			c.EmbedHours = v
			return nil
		}},
	show("EMBED_EXCERPT", "ai search", "audio per track sent to the model", func(c *Config) string { return dur(c.EmbedExcerpt) }),
}

func find(key string) *def {
	for i := range defs {
		if defs[i].key == key {
			return &defs[i]
		}
	}
	return nil
}

// Settings lists every setting of c; stored holds the keys changed in the web UI.
func Settings(c *Config, stored map[string]bool) []Setting {
	out := make([]Setting, 0, len(defs))
	for _, d := range defs {
		s := Setting{Key: d.key, Group: d.group, Help: d.help, Value: d.get(c), Secret: d.secret, Live: d.live, Kind: d.kind, Source: "default",
			Details: details[d.key], Test: testable[d.key]}
		if v, ok := os.LookupEnv(Prefix + d.key); ok && v != "" {
			s.Source = "env"
		}
		if stored[d.key] {
			s.Source = "ui"
		}
		if d.secret && d.key != "DATABASE_URL" {
			s.Value = map[bool]string{true: "set", false: ""}[s.Value != ""]
		}
		out = append(out, s)
	}
	return out
}

// Editable tells whether key can be changed in the web UI.
func Editable(key string) bool {
	d := find(key)
	return d != nil && d.live != "" && d.set != nil
}

// Set changes a setting that can be changed in the web UI (the value as in the environment variable).
func (c *Config) Set(key, value string) error {
	d := find(key)
	if d == nil || d.live == "" || d.set == nil {
		return fmt.Errorf("%s cannot be changed here (environment only)", key)
	}
	return d.set(c, value)
}

// Reset gives a setting back the value of the environment (or the default).
func (c *Config) Reset(key string) error {
	d := find(key)
	if d == nil || d.set == nil {
		return fmt.Errorf("%s cannot be changed here", key)
	}
	fresh, err := Load()
	if err != nil {
		return err
	}
	return d.set(c, d.get(fresh))
}

// checkHours checks "from-to" in hours (to exclusive, "22-6" wraps midnight); empty = any time.
func checkHours(v string) error {
	if v == "" {
		return nil
	}
	a, b, ok := strings.Cut(v, "-")
	from, e1 := strconv.Atoi(strings.TrimSpace(a))
	to, e2 := strconv.Atoi(strings.TrimSpace(b))
	if !ok || e1 != nil || e2 != nil || from < 0 || from > 23 || to < 0 || to > 24 || from == to {
		return fmt.Errorf("EMBED_HOURS: from-to in hours, e.g. 1-7 or 22-6, or empty")
	}
	return nil
}
