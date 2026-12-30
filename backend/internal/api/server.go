// Package api is the REST API: library browsing with keyset pagination, search, favorites,
// range streaming, auth and admin endpoints.
package api

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/cast"
	"plainaudiofs/internal/config"
	"plainaudiofs/internal/cover"
	"plainaudiofs/internal/embed"
	"plainaudiofs/internal/scanner"
	"plainaudiofs/internal/transcode"
	"plainaudiofs/internal/version"
)

const cookieName = "pafs_session"

// csrfHeader must be "1" on every state-changing request (see csrf).
const csrfHeader = "X-Pafs"

type Server struct {
	cfg          *config.Config
	pool         *pgxpool.Pool
	auth         *auth.Store
	scanner      *scanner.Scanner
	web          http.Handler
	chat         *chatHub
	emb          *embed.Client // nil = AI search off
	covers       *covers
	picks        coverPicks        // cover candidates the admin picks from
	index        indexRun          // the ai analysis run by the server (settings > ai search)
	atlas        atlasCache        // the ai atlas, kept for an hour
	dupes        dupCache          // the same recordings on several releases (ai_duplicates.go)
	downloadSlot chan struct{}     // one download (track or release zip) at a time on the whole server
	online       *cover.Online     // covers (PAFS_COVER_ONLINE) and facts (PAFS_INFO_ONLINE) from the web
	infos        *covers           // one facts lookup per release at a time
	labelInfos   *covers           // one facts lookup per label at a time
	labelLogos   *covers           // one logo download per label at a time
	cast         *cast.Manager     // nil = casting off (or not started: StartCast)
	ffmpeg       *transcode.FFmpeg // nil = no transcoding
	transcodes   chan struct{}     // free slots for ffmpeg processes (PAFS_TRANSCODE_MAX)
	started      time.Time

	statsMu  sync.Mutex
	statsTry time.Time // last fill of library_stats on demand

	genOpts  genOptionsCache
	genreJob audiobookGenreJob // the genre of audiobooks (metadata.go)

	quickMu       sync.Mutex
	aiCoverage    [3]int64            // analysed, total, failed tracks (ai/status, counting takes a second)
	aiCoverageAt  time.Time           // when aiCoverage was counted
	wantedChecked map[int64]time.Time // when the wish list of a user was last compared with the collection
	proxyWarned   map[string]bool     // unknown proxies logged by unknownProxy
}

func New(cfg *config.Config, pool *pgxpool.Pool, a *auth.Store, sc *scanner.Scanner, web http.Handler) *Server {
	s := &Server{cfg: cfg, pool: pool, auth: a, scanner: sc, web: web, chat: newChatHub(), covers: newCovers(), downloadSlot: make(chan struct{}, 1), infos: newCovers(), labelInfos: newCovers(), labelLogos: newCovers(), started: time.Now()}
	s.transcodes = make(chan struct{}, max(cfg.TranscodeMax, 2))
	if s.ffmpeg = transcode.Detect(cfg.FFmpeg); s.ffmpeg == nil {
		slog.Info("transcoding off: no ffmpeg with libopus and libmp3lame found (PAFS_FFMPEG)", "ffmpeg", cfg.FFmpeg)
	}
	if cfg.EmbedURL != "" {
		s.emb = embed.NewClient(cfg.EmbedURL)
	}
	// one client for covers and facts: they share the request rates of the APIs; whether they are
	// asked at all is read from cfg on every lookup (the admin can switch them while the server runs)
	o := cover.NewOnline(cfg.CoverSources, version.Name+"/"+version.String()+" ( "+version.Source+" )")
	o.MB, o.CAA, o.Deezer, o.ITunes, o.Discogs = cfg.CoverMBURL, cfg.CoverCAAURL, cfg.CoverDeezerURL, cfg.CoverITunesURL, cfg.CoverDiscogsURL
	o.DiscogsToken = cfg.CoverDiscogsToken
	o.Wikidata, o.Wikipedia, o.Commons = cfg.InfoWikidataURL, cfg.InfoWikipediaURL, cfg.InfoCommonsURL
	o.LastFM, o.LastFMKey = cfg.InfoLastFMURL, cfg.InfoLastFMKey
	s.online = o
	if sc != nil {
		// after a scan: the genres of new audiobooks before the scan counts as done (index only; the
		// iTunes part runs in the background)
		sc.OnDone = func() { s.refreshAudiobookGenres(scanCtx, s.genreOnline()) }
	}
	s.startAudiobookGenres()
	return s
}

// coversOnline: the online cover search is on (PAFS_COVER_ONLINE).
func (s *Server) coversOnline() bool { return len(s.cfg.CoverSources) > 0 }

func (s *Server) Handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"name": version.Name, "version": version.String()})
	})
	api.HandleFunc("POST /api/auth/login", s.login)
	api.HandleFunc("POST /api/auth/logout", s.logout)
	api.HandleFunc("GET /api/auth/me", s.user(s.me))
	api.HandleFunc("POST /api/auth/password", s.user(s.changePassword))
	api.HandleFunc("PUT /api/me/prefs", s.user(s.putPrefs))
	api.HandleFunc("GET /api/me/subsonic", s.user(s.subsonicInfo))
	api.HandleFunc("GET /api/me/subsonic/password", s.user(s.subsonicPassword))
	api.HandleFunc("PUT /api/me/subsonic", s.user(s.setSubsonicPassword))
	api.HandleFunc("DELETE /api/me/subsonic", s.user(s.deleteSubsonicPassword))

	api.HandleFunc("GET /api/stats", s.user(s.stats))
	api.HandleFunc("GET /api/system", s.user(s.system))
	api.HandleFunc("GET /api/libraries", s.user(s.libraries))
	api.HandleFunc("GET /api/folders/{id}", s.user(s.folder))
	api.HandleFunc("GET /api/folders/{id}/children", s.user(s.folderChildren))
	api.HandleFunc("GET /api/folders/tree", s.user(s.folderTree))
	api.HandleFunc("GET /api/folders/{id}/tracks", s.user(s.folderTracks))
	api.HandleFunc("GET /api/folders/{id}/all-tracks", s.user(s.folderAllTracks))
	api.HandleFunc("GET /api/folders/{id}/genres", s.user(s.folderGenres))
	api.HandleFunc("GET /api/folders/{id}/index", s.user(s.folderIndex))
	api.HandleFunc("GET /api/folders/{id}/cover", s.coverAuth(s.releaseCover)) // cast devices: ?st= token
	api.HandleFunc("POST /api/folders/{id}/cover/online", s.user(s.coverOnline))
	api.HandleFunc("GET /api/folders/{id}/cover/candidates", s.admin(s.coverCandidates))
	api.HandleFunc("POST /api/folders/{id}/cover/pick", s.admin(s.coverPick))
	api.HandleFunc("POST /api/folders/{id}/cover/upload", s.admin(s.coverUpload))
	api.HandleFunc("GET /api/folders/{id}/cover/query", s.admin(s.coverQueryInfo))
	api.HandleFunc("GET /api/cover-picks/{pick}", s.admin(s.coverPickPreview))
	api.HandleFunc("GET /api/folders/{id}/nfo", s.user(s.releaseNFO))
	api.HandleFunc("GET /api/folders/{id}/info", s.user(s.releaseInfo))
	api.HandleFunc("GET /api/folders/{id}/download", s.user(s.releaseDownload))
	api.HandleFunc("GET /api/tracks/{id}/download", s.user(s.trackDownload))
	api.HandleFunc("GET /api/downloads/check", s.user(s.downloadCheck))
	api.HandleFunc("GET /api/genres", s.user(s.genres))
	api.HandleFunc("GET /api/genres/releases", s.user(s.genreReleases))
	api.HandleFunc("GET /api/releases", s.user(s.releases))
	api.HandleFunc("GET /api/artists", s.user(s.artists))
	api.HandleFunc("GET /api/artists/find", s.user(s.findArtist))
	api.HandleFunc("GET /api/artists/{id}", s.user(s.artist))
	api.HandleFunc("GET /api/artists/{id}/releases", s.user(s.artistReleases))
	api.HandleFunc("GET /api/labels", s.user(s.labels))
	api.HandleFunc("GET /api/labels/{id}", s.user(s.label))
	api.HandleFunc("GET /api/labels/{id}/releases", s.user(s.labelReleases))
	api.HandleFunc("GET /api/labels/{id}/info", s.user(s.labelFacts))
	api.HandleFunc("GET /api/labels/{id}/logo", s.user(s.labelLogo))
	api.HandleFunc("GET /api/tracks/{id}", s.user(s.track))
	api.HandleFunc("POST /api/tracks/batch", s.user(s.tracksBatch))

	api.HandleFunc("GET /api/search", s.user(s.search))
	api.HandleFunc("GET /api/search/releases", s.user(s.searchReleases))
	api.HandleFunc("GET /api/search/tracks", s.user(s.searchTracks))
	api.HandleFunc("GET /api/search/semantic", s.user(s.semanticSearch))
	api.HandleFunc("GET /api/tracks/{id}/similar", s.user(s.similarTrack))
	api.HandleFunc("GET /api/folders/{id}/similar", s.user(s.similarFolder))
	api.HandleFunc("GET /api/ai/status", s.user(s.aiStatus))
	api.HandleFunc("GET /api/ai/insights", s.user(s.aiInsights))
	api.HandleFunc("POST /api/ai/place", s.user(s.aiPlace))
	api.HandleFunc("POST /api/ai/journey", s.user(s.aiJourney))
	api.HandleFunc("GET /api/ai/map", s.user(s.aiMap))
	api.HandleFunc("POST /api/ai/names", s.user(s.aiNames))
	api.HandleFunc("GET /api/ai/find", s.user(s.aiFind))
	api.HandleFunc("GET /api/ai/labels/{id}", s.user(s.groupSound("labels")))
	api.HandleFunc("GET /api/ai/artists/{id}", s.user(s.groupSound("artists")))
	api.HandleFunc("GET /api/ai/misfits", s.user(s.aiMisfits))
	api.HandleFunc("GET /api/ai/duplicates", s.user(s.aiDuplicates))
	api.HandleFunc("GET /api/ai/listening", s.user(s.aiListening))
	api.HandleFunc("GET /api/ai/listeners", s.admin(s.aiListeners))

	api.HandleFunc("GET /api/generator/options", s.user(s.generatorOptions))
	api.HandleFunc("POST /api/generator/run", s.user(s.generatorRun))
	api.HandleFunc("POST /api/generator/tracks", s.user(s.generatorTracks))
	api.HandleFunc("GET /api/playlists", s.user(s.listPlaylists))
	api.HandleFunc("POST /api/playlists", s.user(s.createPlaylist))
	api.HandleFunc("POST /api/playlists/import", s.user(s.importList))
	api.HandleFunc("GET /api/playlists/{id}", s.user(s.getPlaylist))
	api.HandleFunc("PATCH /api/playlists/{id}", s.user(s.updatePlaylist))
	api.HandleFunc("DELETE /api/playlists/{id}", s.user(s.deletePlaylist))
	api.HandleFunc("GET /api/playlists/{id}/tracks", s.user(s.playlistTracks))
	api.HandleFunc("PUT /api/playlists/{id}/tracks", s.user(s.setPlaylistTracks))
	api.HandleFunc("POST /api/playlists/{id}/draw", s.user(s.drawPlaylist))
	api.HandleFunc("GET /api/wanted", s.user(s.listWanted))
	api.HandleFunc("GET /api/wanted/count", s.user(s.wantedCount))
	api.HandleFunc("POST /api/wanted", s.user(s.addWanted))
	api.HandleFunc("DELETE /api/wanted/found", s.user(s.clearFound))
	api.HandleFunc("DELETE /api/wanted/{id}", s.user(s.deleteWanted))

	api.HandleFunc("GET /api/favorites/ids", s.user(s.favoriteIDs))
	api.HandleFunc("GET /api/favorites/folders", s.user(s.favoriteFolders))
	api.HandleFunc("GET /api/favorites/tracks", s.user(s.favoriteTracks))
	api.HandleFunc("GET /api/favorites/artists", s.user(s.favoriteArtists))
	api.HandleFunc("PUT /api/favorites/{kind}/{id}", s.user(s.setFavorite))
	api.HandleFunc("DELETE /api/favorites/{kind}/{id}", s.user(s.unsetFavorite))

	api.HandleFunc("POST /api/plays", s.user(s.recordPlay))
	api.HandleFunc("DELETE /api/plays", s.user(s.clearPlays))
	api.HandleFunc("GET /api/plays/recent", s.user(s.recentPlays))
	api.HandleFunc("GET /api/plays/top", s.user(s.topPlays))

	api.HandleFunc("GET /api/audiobooks", s.user(s.audiobooks))
	api.HandleFunc("GET /api/audiobooks/series", s.user(s.audiobookSeries))
	api.HandleFunc("GET /api/audiobooks/series/{key}/genre", s.user(s.seriesGenre))
	api.HandleFunc("PUT /api/audiobooks/series/{key}/genre", s.admin(s.setSeriesGenre))
	api.HandleFunc("DELETE /api/audiobooks/series/{key}/genre", s.admin(s.setSeriesGenre))
	api.HandleFunc("GET /api/audiobooks/genres", s.user(s.audiobookGenres))
	api.HandleFunc("GET /api/audiobooks/index", s.user(s.audiobookIndex))
	api.HandleFunc("GET /api/audiobooks/continue", s.user(s.continueListening))
	api.HandleFunc("GET /api/audiobooks/progress", s.user(s.allProgress))
	api.HandleFunc("POST /api/audiobooks/progress", s.user(s.postProgress))
	api.HandleFunc("GET /api/folders/{id}/progress", s.user(s.folderProgress))
	api.HandleFunc("PUT /api/folders/{id}/progress", s.user(s.markFinished))
	api.HandleFunc("DELETE /api/folders/{id}/progress", s.user(s.resetProgress))

	api.HandleFunc("GET /api/stream/{id}", s.streamAuth(s.stream))
	api.HandleFunc("HEAD /api/stream/{id}", s.streamAuth(s.stream))

	api.HandleFunc("GET /api/chat/events", s.user(s.chatEvents))
	api.HandleFunc("GET /api/chat/online", s.user(s.chatOnline))
	api.HandleFunc("POST /api/chat/nowplaying", s.user(s.postNowPlaying))
	api.HandleFunc("GET /api/chat/messages", s.user(s.chatMessages))
	api.HandleFunc("POST /api/chat/messages", s.user(s.postChatMessage))
	api.HandleFunc("DELETE /api/chat/messages", s.admin(s.clearChatMessages))
	api.HandleFunc("DELETE /api/chat/messages/{id}", s.user(s.deleteChatMessage))

	api.HandleFunc("GET /api/cast/devices", s.user(s.castDevices))
	api.HandleFunc("POST /api/cast/links", s.user(s.castLinks)) // casting from the browser
	api.HandleFunc("POST /api/cast/devices/refresh", s.user(s.castRefresh))
	api.HandleFunc("PUT /api/cast/{dev}/queue", s.user(s.castQueue))
	api.HandleFunc("POST /api/cast/{dev}/jump", s.user(s.castJump))
	api.HandleFunc("POST /api/cast/{dev}/{action}", s.user(s.castControl))
	api.HandleFunc("DELETE /api/cast/{dev}", s.user(s.castStop))

	api.HandleFunc("GET /api/scan/status", s.user(s.scanStatus))
	api.HandleFunc("POST /api/scan", s.admin(s.startScan))
	api.HandleFunc("POST /api/scan/cancel", s.admin(s.cancelScan))
	api.HandleFunc("GET /api/admin/libraries", s.admin(s.adminLibraries))
	api.HandleFunc("POST /api/admin/libraries", s.admin(s.createLibrary))
	api.HandleFunc("POST /api/admin/libraries/check", s.admin(s.checkLibraryPath))
	api.HandleFunc("POST /api/admin/libraries/order", s.admin(s.reorderLibraries))
	api.HandleFunc("PATCH /api/admin/libraries/{id}", s.admin(s.updateLibrary))
	api.HandleFunc("DELETE /api/admin/libraries/{id}", s.admin(s.deleteLibrary))
	api.HandleFunc("GET /api/admin/settings", s.admin(s.serverSettings))
	api.HandleFunc("GET /api/admin/ai/index", s.admin(s.aiIndexStatus))
	api.HandleFunc("POST /api/admin/ai/index", s.admin(s.aiIndexAction))
	api.HandleFunc("PUT /api/admin/settings/{key}", s.admin(s.setServerSetting))
	api.HandleFunc("DELETE /api/admin/settings/{key}", s.admin(s.setServerSetting))
	api.HandleFunc("POST /api/admin/settings/{key}/test", s.admin(s.testServerSetting))
	api.HandleFunc("GET /api/admin/users", s.admin(s.listUsers))
	api.HandleFunc("POST /api/admin/users", s.admin(s.createUser))
	api.HandleFunc("PATCH /api/admin/users/{id}", s.admin(s.updateUser))
	api.HandleFunc("DELETE /api/admin/users/{id}", s.admin(s.deleteUser))
	api.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { fail(w, http.StatusNotFound, "not found") })

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok", "name": version.Name, "version": version.String()})
	})
	root.HandleFunc("GET /readyz", s.ready)
	root.Handle("/api/", csrf(gzipJSON(api)))
	// Subsonic / OpenSubsonic apps: own credentials per request, no cookies (subsonic.go)
	root.HandleFunc("/rest/", s.subsonic)
	if s.web != nil {
		root.Handle("/", s.web)
	}
	h := logRequests(root, func() bool { return s.cfg.SubsonicLog })
	return securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.unknownProxy(r) // logs a forgotten PAFS_TRUSTED_PROXIES
		h.ServeHTTP(w, r)
	}))
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	io.WriteString(w, "ready")
}

// ---------- auth middleware ----------

type ctxKey struct{}

func currentUser(r *http.Request) auth.User {
	u, _ := r.Context().Value(ctxKey{}).(auth.User)
	return u
}

func (s *Server) user(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var u auth.User
		if s.cfg.AuthMode == "none" {
			if !hostAllowed(r.Host, s.cfg.AllowedHosts) {
				fail(w, http.StatusForbidden, "this host name is not allowed without login: add it to PAFS_ALLOWED_HOSTS")
				return
			}
			var err error
			if u, err = s.auth.DefaultUser(r.Context()); err != nil {
				serverError(w, r, err)
				return
			}
		} else {
			c, err := r.Cookie(cookieName)
			if err != nil {
				fail(w, http.StatusUnauthorized, "not logged in")
				return
			}
			var refreshed bool
			u, refreshed, err = s.auth.UserByToken(r.Context(), c.Value)
			if err != nil {
				serverError(w, r, err)
				return
			}
			if u.ID == 0 {
				fail(w, http.StatusUnauthorized, "session expired")
				return
			}
			if refreshed {
				s.setCookie(w, r, c.Value, s.auth.TTL())
			}
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	}
}

func (s *Server) admin(h http.HandlerFunc) http.HandlerFunc {
	return s.user(func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).IsAdmin {
			fail(w, http.StatusForbidden, "admin only")
			return
		}
		h(w, r)
	})
}

// setCookie marks the session cookie Secure when the browser talks HTTPS: directly, or to a
// trusted reverse proxy (X-Forwarded-Proto). Plain http in the LAN keeps working.
func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, tok string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: tok, Path: "/", MaxAge: int(ttl.Seconds()),
		HttpOnly: true, Secure: s.cfg.SecureCookies || s.isHTTPS(r), SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	for _, p := range s.cfg.TrustedProxies {
		if p.Contains(a.Unmap()) {
			return strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
		}
	}
	return false
}

// csrf: state-changing requests must carry X-Pafs, which a cross-site form cannot set
// (and a cross-site fetch cannot set without a CORS preflight we never answer).
func csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if r.Header.Get(csrfHeader) != "1" {
				fail(w, http.StatusForbidden, "missing "+csrfHeader+" header")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// logRequests logs errors and slow requests; normal traffic stays quiet. While logAll says so
// (setting SUBSONIC_LOG) it also logs, with the user agent, every request answered with 4xx and every
// one outside /rest/ that does not come from a browser: an app that calls something pafs does not have
// (e.g. a Navidrome-only url, which may get the web UI with 200) shows up there.
func logRequests(next http.Handler, logAll func() bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		defer func() {
			if v := recover(); v != nil {
				slog.Error("panic", "path", r.URL.Path, "panic", v)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			d := time.Since(start)
			if sw.status >= 500 || (d > 500*time.Millisecond && !longLived(r.URL.Path)) {
				slog.Warn("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "took", d.Round(time.Millisecond))
			} else if logAll != nil && logAll() && (sw.status >= 400 ||
				!strings.HasPrefix(r.URL.Path, "/rest/") && !strings.Contains(r.UserAgent(), "Mozilla")) {
				slog.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "agent", r.UserAgent())
			}
		}()
		next.ServeHTTP(sw, r)
	})
}

// longLived: audio streams and the chat event stream (no gzip, no slow-request log).
func longLived(path string) bool {
	return strings.HasPrefix(path, "/api/stream/") || path == "/api/chat/events" ||
		strings.HasPrefix(path, "/rest/stream") || strings.HasPrefix(path, "/rest/download")
}

// ---------- gzip for JSON ----------

var gzPool = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed); return w }}

type gzWriter struct {
	http.ResponseWriter
	gz *gzip.Writer
}

func (w *gzWriter) Write(b []byte) (int, error) { return w.gz.Write(b) }

func gzipJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// covers are JPEGs already: gzip would only cost time
		if longLived(r.URL.Path) || strings.HasSuffix(r.URL.Path, "/cover") || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		gz := gzPool.Get().(*gzip.Writer)
		gz.Reset(w)
		defer func() {
			gz.Close()
			gzPool.Put(gz)
		}()
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		next.ServeHTTP(&gzWriter{ResponseWriter: w, gz: gz}, r)
	})
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func serverError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	slog.Error("request failed", "path", r.URL.Path, "err", err)
	fail(w, http.StatusInternalServerError, "internal error")
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func inPrefixes(addr string, list []netip.Prefix) bool {
	a, err := netip.ParseAddr(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	a = a.Unmap()
	return slices.ContainsFunc(list, func(p netip.Prefix) bool { return p.Contains(a) })
}

// unknownProxy: the request was forwarded by a proxy that is not in TRUSTED_PROXIES (or the client
// says so), so where it comes from is not known. The first request of each such proxy in the own
// network is logged: it is most likely a forgotten setting.
func (s *Server) unknownProxy(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-For") == "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || inPrefixes(host, s.cfg.TrustedProxies) {
		return false
	}
	if a, err := netip.ParseAddr(host); err == nil && (a.Unmap().IsPrivate() || a.Unmap().IsLoopback()) {
		s.quickMu.Lock()
		first := !s.proxyWarned[host] && len(s.proxyWarned) < 10
		if first {
			if s.proxyWarned == nil {
				s.proxyWarned = map[string]bool{}
			}
			s.proxyWarned[host] = true
		}
		s.quickMu.Unlock()
		if first {
			slog.Warn("X-Forwarded-For ignored: if this is your reverse proxy, add it to PAFS_TRUSTED_PROXIES (until then all its clients share one login lockout and cannot use the cast devices of this network)", "from", host)
		}
	}
	return true
}

// hostAllowed guards AUTH_MODE=none, where every request acts as admin: a website could point its own
// name to this server and use it through a visitor's browser (DNS rebinding). Allowed are addresses,
// names nobody can register, and those in PAFS_ALLOWED_HOSTS ("*" = any).
func hostAllowed(host string, allowed []string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if _, err := netip.ParseAddr(host); err == nil || !strings.Contains(host, ".") {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return slices.Contains(allowed, host) || slices.Contains(allowed, "*")
}

// clientIP is the address of the client. Behind a reverse proxy listed in TRUSTED_PROXIES it is
// taken from X-Forwarded-For: the rightmost address that is not one of our proxies (anything to
// the left of it was written by the client and could be forged).
func clientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	isTrusted := func(s string) bool { return inPrefixes(s, trusted) }
	if len(trusted) == 0 || !isTrusted(host) {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		h := strings.TrimSpace(hops[i])
		if h == "" {
			continue
		}
		if !isTrusted(h) {
			if a, err := netip.ParseAddr(h); err == nil {
				return a.Unmap().String()
			}
			return host
		}
	}
	return host
}

// limit reads ?limit= (default def, at most max).
func limit(r *http.Request, def, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	return min(n, max)
}

// cursor is the opaque keyset position: the sort values of the last row of a page.
type cursor struct {
	K  string    `json:"k,omitempty"`
	K2 string    `json:"k2,omitempty"`
	N  int16     `json:"n,omitempty"`
	D  int64     `json:"d,omitempty"`
	T  time.Time `json:"t,omitzero"`
	I  int64     `json:"i"`
}

func (c cursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// readCursor returns ok=false when there is no cursor (first page).
func readCursor(r *http.Request) (cursor, bool, error) {
	v := r.URL.Query().Get("cursor")
	if v == "" {
		return cursor{}, false, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return cursor{}, false, err
	}
	var c cursor
	if err := json.Unmarshal(b, &c); err != nil {
		return cursor{}, false, err
	}
	return c, true, nil
}

// Page is the response shape of every paginated list.
type Page[T any] struct {
	Items []T     `json:"items"`
	Next  *string `json:"next"`
	Total *int64  `json:"total,omitempty"`
}

// page cuts the n+1 probe row and builds the next cursor from the last row.
func page[T any](items []T, n int, key func(T) cursor) Page[T] {
	p := Page[T]{Items: items}
	if p.Items == nil {
		p.Items = []T{}
	}
	if len(items) > n {
		p.Items = items[:n]
		c := key(p.Items[n-1]).encode()
		p.Next = &c
	}
	return p
}
