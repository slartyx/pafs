package scanner

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.senan.xyz/taglib"

	"plainaudiofs/internal/normalize"
)

const (
	formatMP3  int16 = 1
	formatFLAC int16 = 2
)

type tagJob struct {
	lib        *library
	folderID   int64
	root       int16
	folderName string
	abs        string
	filename   string
	size       int64
	mtime      time.Time
}

type trackRecord struct {
	folderID                        int64
	root                            int16
	filename, fileSort              string
	size                            int64
	mtime                           time.Time
	format                          int16
	durationMs, bitrate, sampleRate int32
	bitDepth, channels              int16
	title, artist, album            string
	albumArtist, genre, label       string
	year, trackNo, discNo           int16
	sortKey, searchText             string
}

// canRead tells a file that cannot be read right now (share offline) from one taglib cannot parse.
func canRead(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	var b [1]byte
	if _, err := f.ReadAt(b[:], 0); err != nil && err != io.EOF {
		return err
	}
	return nil
}

// readTrack reads tags and audio properties. A file taglib cannot parse is still indexed with
// its file name as title, so it shows up in the folder and can be played. A file that cannot be
// read at all (network error) returns nil: it is not indexed and the next scan tries again.
func (s *Scanner) readTrack(j tagJob) *trackRecord {
	rec := &trackRecord{
		folderID: j.folderID, root: j.root, filename: j.filename, fileSort: normalize.Natural(j.filename),
		size: j.size, mtime: j.mtime, format: formatMP3,
	}
	if strings.EqualFold(filepath.Ext(j.filename), ".flac") {
		rec.format = formatFLAC
	}
	unreadable := func(err error) *trackRecord {
		s.c.errors.Add(1)
		slog.Warn("file not readable, next scan tries again", "file", j.abs, "err", err)
		return nil
	}
	path := j.abs
	if s.cfg.Prefetch {
		type local struct {
			path    string
			cleanup func()
		}
		l, err := retry(j.abs, func() (local, error) {
			if p, c, ok := localCopy(j.abs, j.size); ok {
				return local{p, c}, nil
			}
			return local{}, canRead(j.abs) // nil: readable, just not copied (huge tags): use the original
		})
		if err != nil {
			return unreadable(err)
		}
		if l.path != "" {
			path = l.path
			defer l.cleanup()
		}
	}
	tags, err := taglib.ReadTags(path)
	props, perr := taglib.ReadProperties(path)
	if (err != nil || perr != nil) && path == j.abs {
		if _, rerr := retry(j.abs, func() (struct{}, error) { return struct{}{}, canRead(j.abs) }); rerr != nil {
			return unreadable(rerr)
		}
	}
	if err != nil {
		s.c.errors.Add(1)
		slog.Debug("tags unreadable", "file", j.abs, "err", err)
	}
	if perr == nil {
		rec.durationMs = int32(props.Length.Milliseconds())
		rec.bitrate = int32(props.BitRate)
		rec.sampleRate = int32(props.SampleRate)
		rec.bitDepth = int16(props.BitDepth)
		rec.channels = int16(props.Channels)
	}

	rec.title = first(tags, taglib.Title)
	rec.artist = first(tags, taglib.Artist)
	rec.album = first(tags, taglib.Album)
	rec.albumArtist = first(tags, taglib.AlbumArtist)
	rec.genre = first(tags, taglib.Genre)
	rec.label = first(tags, taglib.Label, "ORGANIZATION", "PUBLISHER")
	rec.year = year(first(tags, taglib.Date, taglib.OriginalDate, "YEAR"))
	rec.trackNo = number(first(tags, taglib.TrackNumber))
	rec.discNo = number(first(tags, taglib.DiscNumber))
	base := strings.TrimSuffix(j.filename, filepath.Ext(j.filename))
	if rec.title == "" {
		rec.title = clean(strings.ReplaceAll(base, "_", " "))
	}
	rec.sortKey = normalize.Natural(rec.artist) + "\x1f" + normalize.Natural(rec.title)
	rec.searchText = normalize.Fold(strings.Join([]string{rec.title, rec.artist, rec.album, rec.albumArtist, base, j.folderName}, " "))
	return rec
}

func first(tags map[string][]string, keys ...string) string {
	for _, k := range keys {
		for _, v := range tags[k] {
			if v = clean(v); v != "" {
				return v
			}
		}
	}
	return ""
}

// clean makes a tag value safe for Postgres text: valid UTF-8, no NUL, bounded length.
func clean(v string) string {
	if !utf8.ValidString(v) {
		v = strings.ToValidUTF8(v, "")
	}
	v = strings.TrimSpace(strings.ReplaceAll(v, "\x00", ""))
	if len(v) > 500 {
		v = v[:500]
		for !utf8.ValidString(v) {
			v = v[:len(v)-1]
		}
	}
	return v
}

func year(v string) int16 {
	if len(v) >= 4 {
		if y, err := strconv.Atoi(v[:4]); err == nil && y > 1000 && y < 3000 {
			return int16(y)
		}
	}
	return 0
}

// number reads "3" or "3/12".
func number(v string) int16 {
	v, _, _ = strings.Cut(v, "/")
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > 9999 {
		return 0
	}
	return int16(n)
}
