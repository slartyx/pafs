package api

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/cover"
)

// Downloads read whole files from the shares, so they are braked like the scan: one download on
// the whole server at a time, read at a limited rate, every read with the IO timeout. Each one is
// logged; a user who goes past the hourly (tracks, releases) or daily (GB) limit is banned from
// downloading for a while. Admins are not limited, only braked.

// errDownloadBusy: another download is running.
var errDownloadBusy = errors.New("another download is running, try again in a moment")

type downloadDenied struct {
	status int
	msg    string
}

// startDownload checks that u may download now, takes the download slot and logs the download.
// The returned func gives the slot back and stores the bytes sent.
func (s *Server) startDownload(ctx context.Context, u auth.User, kind string, folderID, trackID *int64) (func(sent int64), *downloadDenied) {
	if denied := s.mayDownload(ctx, u, kind, true); denied != nil {
		return nil, denied
	}
	select {
	case s.downloadSlot <- struct{}{}:
	default:
		return nil, &downloadDenied{http.StatusTooManyRequests, errDownloadBusy.Error()}
	}
	var id int64
	if err := s.pool.QueryRow(ctx, `INSERT INTO downloads (user_id, kind, folder_id, track_id) VALUES ($1, $2, $3, $4) RETURNING id`,
		u.ID, kind, folderID, trackID).Scan(&id); err != nil {
		<-s.downloadSlot
		return nil, &downloadDenied{http.StatusInternalServerError, "internal server error"}
	}
	slog.Info("download", "user", u.Username, "kind", kind, "folder", folderID, "track", trackID)
	return func(sent int64) {
		<-s.downloadSlot
		if _, err := s.pool.Exec(context.Background(), `UPDATE downloads SET bytes = $2 WHERE id = $1`, id, sent); err != nil {
			slog.Warn("download log", "err", err)
		}
	}, nil
}

// resumeWait: a broken download holds the slot until the server notices, so its resume waits a bit.
const resumeWait = 10 * time.Second

// resumeDownload goes on with a download of the track that u started within the last day: it does not
// count as another track, but the ban and the GB limit apply, it takes the slot and its bytes are
// added. nil and nil: there is none, so the request is a download of its own.
func (s *Server) resumeDownload(ctx context.Context, u auth.User, trackID int64) (func(sent int64), *downloadDenied) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id FROM downloads WHERE user_id = $1 AND kind = 'track' AND track_id = $2
		AND started_at > now() - interval '1 day' ORDER BY started_at DESC LIMIT 1`, u.ID, trackID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, &downloadDenied{http.StatusInternalServerError, "internal server error"}
	}
	if denied := s.mayDownload(ctx, u, "resumed", false); denied != nil {
		return nil, denied
	}
	select {
	case s.downloadSlot <- struct{}{}:
	case <-time.After(resumeWait):
		return nil, &downloadDenied{http.StatusTooManyRequests, errDownloadBusy.Error()}
	case <-ctx.Done():
		return nil, &downloadDenied{http.StatusTooManyRequests, errDownloadBusy.Error()}
	}
	return func(sent int64) {
		<-s.downloadSlot
		if _, err := s.pool.Exec(context.Background(), `UPDATE downloads SET bytes = bytes + $2 WHERE id = $1`, id, sent); err != nil {
			slog.Warn("download log", "err", err)
		}
	}, nil
}

// mayDownload checks permission, ban and limits; ban=false only looks (the check the browser
// makes before it starts a download).
func (s *Server) mayDownload(ctx context.Context, u auth.User, kind string, ban bool) *downloadDenied {
	if !u.MayDownload() {
		return &downloadDenied{http.StatusForbidden, "downloads are not enabled for you"}
	}
	if u.DownloadBanUntil != nil && u.DownloadBanUntil.After(time.Now()) && !u.IsAdmin {
		return &downloadDenied{http.StatusForbidden, "too many downloads: no downloads until " + u.DownloadBanUntil.Local().Format("2006-01-02 15:04")}
	}
	if u.IsAdmin {
		return nil
	}
	until, over, err := s.overDownloadLimit(ctx, u.ID, kind, ban)
	switch {
	case err != nil:
		return &downloadDenied{http.StatusInternalServerError, "internal server error"}
	case over && s.cfg.DownloadBan <= 0:
		return &downloadDenied{http.StatusTooManyRequests, "download limit reached, try again later"}
	case over && ban:
		slog.Warn("download ban", "user", u.Username, "until", until)
		return &downloadDenied{http.StatusTooManyRequests, "too many downloads: no downloads until " + until.Local().Format("2006-01-02 15:04")}
	case over:
		return &downloadDenied{http.StatusTooManyRequests, "download limit reached: one more starts a download ban"}
	}
	return nil
}

// downloadCheck (GET /api/downloads/check?kind=track|release): 204 when a download may start now,
// else the reason as an error.
func (s *Server) downloadCheck(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if kind != "track" && kind != "release" {
		fail(w, 400, "kind must be track or release")
		return
	}
	if denied := s.mayDownload(r.Context(), currentUser(r), kind, false); denied != nil {
		fail(w, denied.status, denied.msg)
		return
	}
	if len(s.downloadSlot) == cap(s.downloadSlot) {
		fail(w, http.StatusTooManyRequests, errDownloadBusy.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// overDownloadLimit tells whether one more download goes past a limit; with ban the ban starts now.
func (s *Server) overDownloadLimit(ctx context.Context, userID int64, kind string, ban bool) (time.Time, bool, error) {
	var releases, tracks, bytes int64
	err := s.pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE kind = 'release' AND started_at > now() - interval '1 hour'),
			count(*) FILTER (WHERE kind = 'track' AND started_at > now() - interval '1 hour'),
			coalesce(sum(bytes), 0)
		FROM downloads WHERE user_id = $1 AND started_at > now() - interval '1 day'`, userID).Scan(&releases, &tracks, &bytes)
	if err != nil {
		return time.Time{}, false, err
	}
	c := s.cfg
	over := c.DownloadMaxGB > 0 && bytes >= int64(c.DownloadMaxGB)<<30 ||
		kind == "release" && c.DownloadMaxReleases > 0 && releases >= int64(c.DownloadMaxReleases) ||
		kind == "track" && c.DownloadMaxTracks > 0 && tracks >= int64(c.DownloadMaxTracks)
	if !over || !ban || c.DownloadBan <= 0 { // DownloadBan 0: refused, but no ban
		return time.Time{}, over, nil
	}
	until := time.Now().Add(c.DownloadBan)
	_, err = s.pool.Exec(ctx, `UPDATE users SET download_ban_until = $2 WHERE id = $1`, userID, until)
	return until, true, err
}

func attachment(name string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}

// trackDownload (GET /api/tracks/{id}/download): the file as it is on the share.
func (s *Server) trackDownload(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	var root, dir, name string
	var folderID int64
	err := s.pool.QueryRow(r.Context(), `
		SELECT coalesce(lb.roots[t.root_idx + 1], lb.root), f.path, t.filename, f.id
		FROM tracks t JOIN folders f ON f.id = t.folder_id JOIN libraries lb ON lb.id = f.library_id
		WHERE t.id = $1`, id).Scan(&root, &dir, &name, &folderID)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "track not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	abs, ok := inside(root, filepath.Join(root, filepath.FromSlash(dir), name))
	if !ok {
		fail(w, 400, "invalid path")
		return
	}
	// a range from somewhere in the file resumes the download started before, if there is one
	var done func(int64)
	var denied *downloadDenied
	if rg := r.Header.Get("Range"); rg != "" && !strings.HasPrefix(rg, "bytes=0-") {
		done, denied = s.resumeDownload(r.Context(), currentUser(r), id)
	}
	if done == nil && denied == nil {
		done, denied = s.startDownload(r.Context(), currentUser(r), "track", &folderID, &id)
	}
	if denied != nil {
		fail(w, denied.status, denied.msg)
		return
	}
	var f *os.File
	var st fs.FileInfo
	err = s.withIOTimeout(func() (e error) {
		if f, e = s.openTrack(abs); e == nil {
			st, e = f.Stat()
		}
		return
	})
	if err != nil || !st.Mode().IsRegular() {
		done(0)
		fail(w, 404, "file not available (moved or share offline?)")
		return
	}
	defer f.Close()
	rd := s.brakedReader(r.Context(), f)
	ct := "audio/mpeg"
	if strings.EqualFold(filepath.Ext(name), ".flac") {
		ct = "audio/flac"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", attachment(name))
	http.ServeContent(w, r, name, st.ModTime(), rd)
	done(rd.n)
}

// releaseDownload (GET /api/folders/{id}/download): a release as an uncompressed zip of its dir
// (named as on the share) with its audio, sfv, nfo, m3u and images (also in CD1, Covers, ... below it); no site files (.message,
// .ioFTPD, ...) and no hidden dirs like [ZS].
func (s *Server) releaseDownload(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	var isRelease, isDisc bool
	var parent *int64
	var name, rel string
	var roots []string
	err := s.pool.QueryRow(r.Context(), `SELECT f.is_release, f.is_disc, f.parent_id, f.name, f.path,
			CASE WHEN cardinality(lb.roots) > 0 THEN lb.roots ELSE ARRAY[lb.root] END
		FROM folders f JOIN libraries lb ON lb.id = f.library_id WHERE f.id = $1`, id).Scan(&isRelease, &isDisc, &parent, &name, &rel, &roots)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "folder not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	if isDisc && parent != nil { // a disc downloads its whole release
		id = *parent
		err = s.pool.QueryRow(r.Context(), `SELECT is_release, name, path FROM folders WHERE id = $1`, id).Scan(&isRelease, &name, &rel)
		if err != nil {
			serverError(w, r, err)
			return
		}
	}
	if !isRelease {
		fail(w, 404, "only releases can be downloaded")
		return
	}
	done, denied := s.startDownload(r.Context(), currentUser(r), "release", &id, nil)
	if denied != nil {
		fail(w, denied.status, denied.msg)
		return
	}
	var sent int64
	defer func() { done(sent) }()
	files, err := s.releaseFiles(roots, rel)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "release not available right now (share offline?)")
		return
	}
	if len(files) == 0 {
		fail(w, 404, "no files to download")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", attachment(name+".zip"))
	cw := &countWriter{w: w}
	zw := zip.NewWriter(cw)
	// the release dir itself (and CD1/, Covers/, ... below it) as entries: unpacked, it is the dir
	// with its original name
	dirs := map[string]bool{}
	mkdir := func(d string) error {
		if dirs[d] {
			return nil
		}
		dirs[d] = true
		h := &zip.FileHeader{Name: d + "/", Method: zip.Store, Modified: time.Now()}
		h.SetMode(fs.ModeDir | 0o755)
		_, err := zw.CreateHeader(h)
		return err
	}
	for _, f := range files {
		err := mkdir(name)
		for i, c := range f.rel {
			if c == '/' && err == nil {
				err = mkdir(name + "/" + f.rel[:i])
			}
		}
		if err == nil {
			err = s.zipFile(r.Context(), zw, name+"/"+f.rel, f)
		}
		if err != nil {
			// the zip is cut short: the browser shows the download as failed
			slog.Warn("download: release cut short", "release", name, "file", f.rel, "err", err)
			sent = cw.n
			return
		}
	}
	zw.Close()
	sent = cw.n
}

type releaseFile struct {
	abs, rel string
	size     int64
	mtime    time.Time
}

// downloadable: the files of a release worth keeping (audio, checksums, NFO, playlist, pictures).
func downloadable(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp3", ".flac", ".sfv", ".nfo", ".m3u":
		return !strings.HasPrefix(name, ".")
	}
	return cover.IsImage(name)
}

// releaseFiles lists the downloadable files of a release in every root (the first root wins for
// a path in two), down to two dir levels below it.
func (s *Server) releaseFiles(roots []string, rel string) ([]releaseFile, error) {
	var files []releaseFile
	seen := map[string]bool{}
	listed := false
	var walk func(root, sub string, depth int) error
	walk = func(root, sub string, depth int) error {
		dir := filepath.Join(root, filepath.FromSlash(rel), filepath.FromSlash(sub))
		var entries []fs.DirEntry
		if err := s.withIOTimeout(func() (e error) { entries, e = os.ReadDir(dir); return }); err != nil {
			return err
		}
		for _, e := range entries {
			p := path.Join(sub, e.Name())
			if e.IsDir() {
				if depth < 2 && !strings.HasPrefix(e.Name(), ".") && (s.cfg.HideDirs == nil || !s.cfg.HideDirs.MatchString(e.Name())) {
					if err := walk(root, p, depth+1); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return err
					}
				}
				continue
			}
			if !e.Type().IsRegular() || !downloadable(e.Name()) || seen[strings.ToLower(p)] {
				continue
			}
			var info fs.FileInfo
			if err := s.withIOTimeout(func() (e2 error) { info, e2 = e.Info(); return }); err != nil {
				return err
			}
			seen[strings.ToLower(p)] = true
			files = append(files, releaseFile{abs: filepath.Join(dir, e.Name()), rel: p, size: info.Size(), mtime: info.ModTime()})
		}
		return nil
	}
	for _, root := range roots {
		err := walk(root, "", 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			slog.Warn("download: release not readable", "dir", filepath.Join(root, rel), "err", err)
			return nil, errShareOffline
		}
		listed = true
	}
	if !listed {
		return nil, nil
	}
	slices.SortFunc(files, func(a, b releaseFile) int {
		// files of the release dir first, then the subdirs
		if da, db := strings.Count(a.rel, "/"), strings.Count(b.rel, "/"); da != db {
			return da - db
		}
		return strings.Compare(strings.ToLower(a.rel), strings.ToLower(b.rel))
	})
	return files, nil
}

func (s *Server) zipFile(ctx context.Context, zw *zip.Writer, name string, f releaseFile) error {
	var src *os.File
	if err := s.withIOTimeout(func() (e error) { src, e = os.Open(f.abs); return }); err != nil {
		return err
	}
	defer src.Close()
	h := &zip.FileHeader{Name: name, Method: zip.Store, Modified: f.mtime}
	h.SetMode(0o644)
	dst, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, s.brakedReader(ctx, src))
	return err
}

// inside returns abs when it lies below root.
func inside(root, abs string) (string, bool) {
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return abs, true
}

// openTrack opens an indexed file. The scanner skips symlinks unless PAFS_FOLLOW_SYMLINKS is on; a file
// replaced by one since the last scan is not opened either.
func (s *Server) openTrack(abs string) (*os.File, error) {
	if !s.cfg.FollowSymlinks {
		st, err := os.Lstat(abs)
		if err != nil {
			return nil, err
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			return nil, errors.New("symlink (see PAFS_FOLLOW_SYMLINKS)")
		}
	}
	return os.Open(abs)
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// brakedFile reads a share file for a download: every read with the IO timeout, at most
// DownloadMBPerSec, and it stops when the client is gone.
type brakedFile struct {
	f    *os.File
	s    *Server
	ctx  context.Context
	n    int64 // bytes read
	t0   time.Time
	rate float64 // bytes per second, 0 = no limit
}

func (s *Server) brakedReader(ctx context.Context, f *os.File) *brakedFile {
	return &brakedFile{f: f, s: s, ctx: ctx, t0: time.Now(), rate: float64(s.cfg.DownloadMBPerSec) * (1 << 20)}
}

func (b *brakedFile) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > 256<<10 {
		p = p[:256<<10]
	}
	var n int
	var rerr error
	if err := b.s.withIOTimeout(func() error { n, rerr = b.f.Read(p); return nil }); err != nil {
		return 0, err
	}
	b.n += int64(n)
	if b.rate > 0 {
		if ahead := time.Duration(float64(b.n)/b.rate*float64(time.Second)) - time.Since(b.t0); ahead > 0 {
			select {
			case <-time.After(ahead):
			case <-b.ctx.Done():
				return n, b.ctx.Err()
			}
		}
	}
	return n, rerr
}

func (b *brakedFile) Seek(off int64, whence int) (int64, error) {
	return b.f.Seek(off, whence)
}
