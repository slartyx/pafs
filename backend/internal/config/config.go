// Package config reads the server configuration from environment variables. Every variable has the
// prefix PAFS_ (PAFS_DATABASE_URL, PAFS_LIBRARIES, ...); the names below are given without it.
package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"plainaudiofs/internal/fsx"
	"plainaudiofs/internal/version"
)

// Library is one tree in the folder browser. With several roots their folders are merged:
// the same relative path in two roots is one folder.
type Library struct {
	Name       string
	Roots      []string
	LabelDirs  bool // first level below the roots are label folders like Ninja_Tune_(ZEN)
	ArtistDirs bool // first level below the roots are artist folders like The_Doors
}

type Config struct {
	DatabaseURL       string
	ListenAddr        string
	MusicDir          string
	Libraries         []Library
	HideDirs          *regexp.Regexp
	FollowSymlinks    bool
	ScanOnStart       string // off | quick | full
	ScanIntervalQuick time.Duration
	ScanIntervalFull  time.Duration
	DirConcurrency    int
	TagWorkers        int
	BatchSize         int
	AuthMode          string // users | none
	AdminUser         string
	AdminPassword     string
	SessionTTL        time.Duration
	SecureCookies     bool
	SortArticles      []string
	LabelAliases      string         // optional label alias file: label name = label folder or code
	Prefetch          bool           // read tag regions with a few large reads into a local sparse copy (network shares)
	MaxFilesPerSec    int            // tag reads per second, 0 = unlimited (protects weak shares)
	IOTimeout         time.Duration  // a file or folder access that takes longer is skipped
	MaxHung           int            // the scan stops after this many timeouts (share not responding)
	TrustedProxies    []netip.Prefix // reverse proxies whose X-Forwarded-For is believed
	AllowedHosts      []string       // host names accepted with AUTH_MODE=none besides addresses and local names
	CacheDir          string         // local cache (scaled covers), so the shares are read once per cover
	CoverSources      []string       // online cover search when the release has none, in this order (empty = off)
	CoverMBURL        string         // MusicBrainz base URL (tests point these elsewhere)
	CoverCAAURL       string         // Cover Art Archive base URL
	CoverDeezerURL    string         // Deezer API base URL
	CoverITunesURL    string         // iTunes Search API base URL
	CoverDiscogsURL   string         // Discogs API base URL
	CoverDiscogsToken string         // Discogs personal access token; empty = Discogs is skipped
	InfoOnline        bool           // facts about artist, album and label (MusicBrainz, Wikipedia, Discogs) and label logos
	SubsonicLog       bool           // log every Subsonic call of the apps (api/subsonic.go ssLogCall)
	SubsonicArtistMin int            // the artist lists of the apps hold artists with at least this many releases
	InfoWikidataURL   string
	InfoWikipediaURL  string
	InfoCommonsURL    string // Wikimedia Commons (label logos)
	InfoLastFMURL     string
	InfoLastFMKey     string // Last.fm API key; empty = Last.fm is not asked
	FFmpeg            string // ffmpeg binary for transcoding (name in PATH or a path)
	TranscodeMax      int    // transcodes running at the same time
	SourceURL         string // link to the source code (settings > system & statistics)

	EmbedURL     string        // embedder service (CLAP); empty = AI search off
	EmbedPerSec  float64       // audio excerpts read per second while indexing
	EmbedExcerpt time.Duration // audio per track sent to the model
	EmbedHours   string        // e.g. "1-7": the indexer only reads from the shares 01:00-06:59; empty = any time
	EmbedAuto    bool          // the server analyses the tracks without a vector by itself, in EmbedHours

	Cast        bool           // play on network devices (Google Cast, UPnP / DLNA)
	CastUPnP    bool           // also look for UPnP / DLNA renderers (Kodi, HEOS, TVs)
	CastBaseURL string         // URL the devices use to reach pafs; empty = local address of the device connection
	CastDevices []CastDevice   // devices at fixed addresses (networks without multicast, e.g. a Docker bridge)
	CastClients []netip.Prefix // clients that see and control the devices of the server's network; empty = private, loopback and link-local addresses

	// downloads (tracks 1:1, releases as zip): one at a time, read at most DownloadMBPerSec from the
	// share (0 = no limit); more than the limits in an hour (tracks, releases) or a day (GB) bans
	// the user from downloading for DownloadBan (0 = no limit)
	DownloadMBPerSec    int
	DownloadMaxReleases int
	DownloadMaxTracks   int
	DownloadMaxGB       int
	DownloadBan         time.Duration
}

// CastDevice is a device given in PAFS_CAST_DEVICES instead of being discovered.
type CastDevice struct {
	Name string
	Addr string // host:port (Cast), or the URL of a UPnP device description
}

const defaultHide = `^\[|^\(incomplete\)|^\(no-|^\.|^@eaDir$|^#recycle$|^\$RECYCLE\.BIN$|^System Volume Information$|^lost\+found$`

func Load() (*Config, error) {
	c := &Config{
		DatabaseURL:       env("DATABASE_URL", "postgres://pafs:pafs@localhost:5432/plainaudiofs"),
		ListenAddr:        env("LISTEN_ADDR", ":8080"),
		MusicDir:          env("MUSIC_DIR", "/music"),
		FollowSymlinks:    envBool("FOLLOW_SYMLINKS", false),
		ScanOnStart:       strings.ToLower(env("SCAN_ON_START", "quick")),
		DirConcurrency:    envInt("SCAN_DIR_CONCURRENCY", 16),
		TagWorkers:        envInt("SCAN_TAG_WORKERS", runtime.NumCPU()*2),
		BatchSize:         envInt("SCAN_BATCH_SIZE", 1000),
		AuthMode:          strings.ToLower(env("AUTH_MODE", "users")),
		AdminUser:         env("ADMIN_USER", "admin"),
		AdminPassword:     getenv("ADMIN_PASSWORD"),
		SecureCookies:     envBool("SECURE_COOKIES", false),
		LabelAliases:      getenv("LABEL_ALIASES"),
		Prefetch:          envBool("SCAN_PREFETCH", true),
		MaxFilesPerSec:    envInt("SCAN_MAX_FILES_PER_SEC", 0),
		MaxHung:           envInt("SCAN_MAX_HUNG", 5),
		CacheDir:          env("CACHE_DIR", defaultCacheDir()),
		CoverMBURL:        env("COVER_MB_URL", "https://musicbrainz.org"),
		CoverCAAURL:       env("COVER_CAA_URL", "https://coverartarchive.org"),
		CoverDeezerURL:    env("COVER_DEEZER_URL", "https://api.deezer.com"),
		CoverITunesURL:    env("COVER_ITUNES_URL", "https://itunes.apple.com"),
		CoverDiscogsURL:   env("COVER_DISCOGS_URL", "https://api.discogs.com"),
		CoverDiscogsToken: getenv("COVER_DISCOGS_TOKEN"),
		InfoOnline:        envBool("INFO_ONLINE", true),
		SubsonicLog:       envBool("SUBSONIC_LOG", false),
		SubsonicArtistMin: envInt("SUBSONIC_ARTISTS_MIN_RELEASES", 1),
		InfoWikidataURL:   env("INFO_WIKIDATA_URL", "https://www.wikidata.org"),
		InfoWikipediaURL:  env("INFO_WIKIPEDIA_URL", "https://en.wikipedia.org"),
		InfoCommonsURL:    env("INFO_COMMONS_URL", "https://commons.wikimedia.org"),
		InfoLastFMURL:     env("INFO_LASTFM_URL", "https://ws.audioscrobbler.com"),
		InfoLastFMKey:     getenv("LASTFM_KEY"),
		FFmpeg:            env("FFMPEG", "ffmpeg"),
		TranscodeMax:      envInt("TRANSCODE_MAX", runtime.NumCPU()),
		SourceURL:         env("SOURCE_URL", version.Source),
		EmbedURL:          getenv("EMBED_URL"),
		EmbedHours:        getenv("EMBED_HOURS"),
		EmbedAuto:         envBool("EMBED_AUTO", false),
		Cast:              envBool("CAST", true),
		CastUPnP:          envBool("CAST_UPNP", true),

		DownloadMBPerSec:    envInt("DOWNLOAD_MB_PER_SEC", 10),
		DownloadMaxReleases: envInt("DOWNLOAD_MAX_RELEASES", 10),
		DownloadMaxTracks:   envInt("DOWNLOAD_MAX_TRACKS", 100),
		DownloadMaxGB:       envInt("DOWNLOAD_MAX_GB", 20),
	}
	var err error
	if c.ScanIntervalQuick, err = envDur("SCAN_INTERVAL_QUICK", 6*time.Hour); err != nil {
		return nil, err
	}
	// quick scans do not look at old releases, so the dates of all of them are checked once a week
	if c.ScanIntervalFull, err = envDur("SCAN_INTERVAL_FULL", 7*24*time.Hour); err != nil {
		return nil, err
	}
	if c.IOTimeout, err = envDur("SCAN_IO_TIMEOUT", time.Minute); err != nil {
		return nil, err
	}
	if c.DownloadBan, err = envDur("DOWNLOAD_BAN", 24*time.Hour); err != nil {
		return nil, err
	}
	if c.EmbedExcerpt, err = envDur("EMBED_EXCERPT", 30*time.Second); err != nil {
		return nil, err
	}
	if c.EmbedPerSec, err = strconv.ParseFloat(env("EMBED_PER_SEC", "2"), 64); err != nil || c.EmbedPerSec <= 0 {
		return nil, fmt.Errorf(Prefix + "EMBED_PER_SEC must be a positive number")
	}
	if c.SessionTTL, err = envDur("SESSION_TTL", 30*24*time.Hour); err != nil {
		return nil, err
	}
	if c.HideDirs, err = regexp.Compile(env("HIDE_DIRS", defaultHide)); err != nil {
		return nil, fmt.Errorf(Prefix+"HIDE_DIRS: %w", err)
	}
	for _, a := range strings.Split(env("SORT_ARTICLES", "the,die,der,das,les,la,le"), ",") {
		if a = strings.TrimSpace(strings.ToLower(a)); a != "" {
			c.SortArticles = append(c.SortArticles, a)
		}
	}
	if c.CoverSources, err = coverSources(env("COVER_ONLINE", "true")); err != nil {
		return nil, err
	}
	switch c.ScanOnStart {
	case "off", "quick", "full":
	default:
		return nil, fmt.Errorf(Prefix + "SCAN_ON_START must be off, quick or full")
	}
	switch c.AuthMode {
	case "users", "none":
	default:
		return nil, fmt.Errorf(Prefix + "AUTH_MODE must be users or none")
	}
	if c.TranscodeMax < 1 {
		return nil, fmt.Errorf(Prefix + "TRANSCODE_MAX must be at least 1")
	}
	if c.BatchSize < 1 || c.DirConcurrency < 1 || c.TagWorkers < 1 {
		return nil, fmt.Errorf("scan concurrency and batch size must be positive")
	}
	for _, p := range strings.Split(getenv("TRUSTED_PROXIES"), ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if !strings.Contains(p, "/") {
			if a, err := netip.ParseAddr(p); err == nil {
				p = netip.PrefixFrom(a, a.BitLen()).String()
			}
		}
		pref, err := netip.ParsePrefix(p)
		if err != nil {
			return nil, fmt.Errorf(Prefix+"TRUSTED_PROXIES: %q is no IP or CIDR", p)
		}
		c.TrustedProxies = append(c.TrustedProxies, pref.Masked())
	}
	for _, h := range strings.Split(getenv("ALLOWED_HOSTS"), ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			c.AllowedHosts = append(c.AllowedHosts, h)
		}
	}
	if c.Libraries, err = ParseLibraries(getenv("LIBRARIES"), c.MusicDir); err != nil {
		return nil, err
	}
	if c.CastClients, err = ParsePrefixes("CAST_CLIENTS", getenv("CAST_CLIENTS")); err != nil {
		return nil, err
	}
	if c.CastBaseURL, err = ParseCastBaseURL(getenv("CAST_BASE_URL")); err != nil {
		return nil, err
	}
	if c.CastDevices, err = ParseCastDevices(getenv("CAST_DEVICES")); err != nil {
		return nil, err
	}
	return c, nil
}

// ParsePrefixes reads a comma separated list of IP addresses and CIDR ranges (PAFS_CAST_CLIENTS).
func ParsePrefixes(name, v string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, p := range strings.Split(v, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.Contains(p, "/") {
			if a, err := netip.ParseAddr(p); err == nil {
				p = netip.PrefixFrom(a, a.BitLen()).String()
			}
		}
		pref, err := netip.ParsePrefix(p)
		if err != nil {
			return nil, fmt.Errorf(Prefix+name+": %q is no IP or CIDR", p)
		}
		out = append(out, pref.Masked())
	}
	return out, nil
}

// ParseCastBaseURL checks PAFS_CAST_BASE_URL="http://192.168.1.10:8080" (no path, no trailing slash).
func ParseCastBaseURL(v string) (string, error) {
	v = strings.TrimRight(strings.TrimSpace(v), "/")
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" {
		return "", fmt.Errorf(Prefix+"CAST_BASE_URL: %q is not like http://192.168.1.10:8080", v)
	}
	return v, nil
}

// ParseCastDevices reads PAFS_CAST_DEVICES="wohnzimmer=192.168.1.50;küche=192.168.1.51:8009;
// kodi=http://192.168.1.60:1593/description.xml": host[:port] is a Cast device (port 8009 when left
// out), an http URL the description of a UPnP / DLNA renderer.
func ParseCastDevices(spec string) ([]CastDevice, error) {
	var list []CastDevice
	for _, part := range strings.Split(spec, ";") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		name, addr, ok := strings.Cut(part, "=")
		name, addr = strings.TrimSpace(name), strings.TrimSpace(addr)
		if !ok || name == "" || addr == "" {
			return nil, fmt.Errorf(Prefix+"CAST_DEVICES: %q is not name=host[:port] or name=http://…", part)
		}
		if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
			if u, err := url.Parse(addr); err != nil || u.Host == "" {
				return nil, fmt.Errorf(Prefix+"CAST_DEVICES: %q has no valid URL", part)
			}
			list = append(list, CastDevice{Name: name, Addr: addr})
			continue
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			addr = net.JoinHostPort(strings.Trim(addr, "[]"), "8009")
		}
		host, port, err := net.SplitHostPort(addr)
		if p, perr := strconv.Atoi(port); err != nil || host == "" || perr != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf(Prefix+"CAST_DEVICES: %q has no valid host[:port]", part)
		}
		list = append(list, CastDevice{Name: name, Addr: addr})
	}
	return list, nil
}

// ParseLibraries reads PAFS_LIBRARIES="Labels=/music/labels+/music/labels_b|labels;Months=/music/mp3":
// ";" separates libraries, "+" joins several roots into one merged library, "|labels" is an option.
// Without it every directory directly below musicDir becomes a library.
func ParseLibraries(spec, musicDir string) ([]Library, error) {
	var libs []Library
	seen := map[string]bool{}
	for _, part := range strings.Split(spec, ";") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		name, rest, ok := strings.Cut(part, "=")
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf(Prefix+"LIBRARIES: %q is not Name=/path[|labels|artists]", part)
		}
		fields := strings.Split(rest, "|")
		lib := Library{Name: strings.TrimSpace(name)}
		for _, root := range strings.Split(fields[0], "+") {
			if root = strings.TrimSpace(root); root != "" {
				lib.Roots = append(lib.Roots, filepath.Clean(root))
			}
		}
		if len(lib.Roots) == 0 {
			return nil, fmt.Errorf(Prefix+"LIBRARIES: %q has no path", part)
		}
		for _, opt := range fields[1:] {
			switch strings.ToLower(strings.TrimSpace(opt)) {
			case "labels":
				lib.LabelDirs = true
			case "artists":
				lib.ArtistDirs = true
			case "":
			default:
				return nil, fmt.Errorf(Prefix+"LIBRARIES: unknown option %q", opt)
			}
		}
		if lib.LabelDirs && lib.ArtistDirs {
			return nil, fmt.Errorf(Prefix+"LIBRARIES: %q: |labels and |artists exclude each other", lib.Name)
		}
		if seen[strings.ToLower(lib.Name)] {
			return nil, fmt.Errorf(Prefix+"LIBRARIES: duplicate name %q", lib.Name)
		}
		seen[strings.ToLower(lib.Name)] = true
		libs = append(libs, lib)
	}
	if len(libs) > 0 {
		return libs, nil
	}
	entries, err := os.ReadDir(musicDir)
	if err != nil {
		return nil, nil // no default libraries: add them in Settings > Libraries
	}
	for _, e := range entries {
		if fsx.IsDir(musicDir, e, false) && !strings.HasPrefix(e.Name(), ".") {
			libs = append(libs, Library{Name: e.Name(), Roots: []string{filepath.Join(musicDir, e.Name())}})
		}
	}
	sort.Slice(libs, func(i, j int) bool { return strings.ToLower(libs[i].Name) < strings.ToLower(libs[j].Name) })
	return libs, nil
}

// CoverSourceNames are the online cover sources, in the order "true" asks them.
var CoverSourceNames = []string{"musicbrainz", "deezer", "itunes", "discogs"}

// coverSources reads COVER_ONLINE: true (all, in the default order), false / off (none), or a comma
// separated list of sources in the order to ask them.
func coverSources(v string) ([]string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if b, err := strconv.ParseBool(v); err == nil {
		if b {
			return CoverSourceNames, nil
		}
		return nil, nil
	}
	if v == "off" || v == "none" {
		return nil, nil
	}
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		if !slices.Contains(CoverSourceNames, s) {
			return nil, fmt.Errorf(Prefix+"COVER_ONLINE: unknown source %q (true, false or a list of %s)", s, strings.Join(CoverSourceNames, ", "))
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// defaultCacheDir is the user cache directory (%LocalAppData%, ~/.cache), else the temp directory.
func defaultCacheDir() string {
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "plainaudiofs")
	}
	return filepath.Join(os.TempDir(), "plainaudiofs")
}

// Prefix of every environment variable.
const Prefix = "PAFS_"

func getenv(k string) string { return os.Getenv(Prefix + k) }

func env(k, def string) string {
	if v, ok := os.LookupEnv(Prefix + k); ok && v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(getenv(k)); err == nil {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	if v, err := strconv.ParseBool(getenv(k)); err == nil {
		return v
	}
	return def
}

func envDur(k string, def time.Duration) (time.Duration, error) {
	v := getenv(k)
	if v == "" {
		return def, nil
	}
	if v == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s%s: %w", Prefix, k, err)
	}
	return d, nil
}
