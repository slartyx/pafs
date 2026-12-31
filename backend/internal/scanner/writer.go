package scanner

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

type writeItem struct {
	rec      *trackRecord
	deleteID int64
	folderID int64 // of a deleted track
}

var copyCols = []string{
	"folder_id", "root_idx", "filename", "file_sort", "size", "mtime", "format", "duration_ms", "bitrate_kbps", "sample_rate",
	"bit_depth", "channels", "title", "artist", "album", "album_artist", "genre", "label", "year", "track_no",
	"disc_no", "sort_key", "search_text",
}

const createStaging = `
CREATE TEMP TABLE IF NOT EXISTS scan_tracks (
	folder_id bigint, root_idx smallint, filename text, file_sort text, size bigint, mtime timestamptz, format smallint,
	duration_ms int, bitrate_kbps int, sample_rate int, bit_depth smallint, channels smallint, title text,
	artist text, album text, album_artist text, genre text, label text, year smallint, track_no smallint,
	disc_no smallint, sort_key text, search_text text
) ON COMMIT DELETE ROWS`

const mergeStaging = `
WITH up AS (
	INSERT INTO tracks (folder_id, root_idx, filename, file_sort, size, mtime, format, duration_ms, bitrate_kbps, sample_rate,
		bit_depth, channels, title, artist, album, album_artist, genre, label, year, track_no, disc_no, sort_key, search_text)
	SELECT folder_id, root_idx, filename, file_sort, size, mtime, format, duration_ms, bitrate_kbps, sample_rate,
		bit_depth, channels, title, artist, album, album_artist, genre, label, year, track_no, disc_no, sort_key, search_text
	FROM scan_tracks
	ON CONFLICT (folder_id, root_idx, filename) DO UPDATE SET file_sort = EXCLUDED.file_sort, size = EXCLUDED.size,
		mtime = EXCLUDED.mtime, format = EXCLUDED.format, duration_ms = EXCLUDED.duration_ms,
		bitrate_kbps = EXCLUDED.bitrate_kbps, sample_rate = EXCLUDED.sample_rate, bit_depth = EXCLUDED.bit_depth,
		channels = EXCLUDED.channels, title = EXCLUDED.title, artist = EXCLUDED.artist, album = EXCLUDED.album,
		album_artist = EXCLUDED.album_artist, genre = EXCLUDED.genre, label = EXCLUDED.label, year = EXCLUDED.year,
		track_no = EXCLUDED.track_no, disc_no = EXCLUDED.disc_no, sort_key = EXCLUDED.sort_key,
		search_text = EXCLUDED.search_text, updated_at = now()
	RETURNING (xmax = 0) AS inserted
)
SELECT count(*) FILTER (WHERE inserted), count(*) FILTER (WHERE NOT inserted) FROM up`

// writer is the only goroutine writing tracks: batches of BatchSize go into one transaction
// (COPY into a temp table, then one INSERT ... ON CONFLICT). After an error it keeps draining
// the channel so the tag workers never block, and reports the first error at the end.
func (r *run) writer(ctx context.Context) error {
	s := r.s
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		for range r.writes {
		}
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, createStaging); err != nil {
		for range r.writes {
		}
		return err
	}

	batch := make([]*trackRecord, 0, s.cfg.BatchSize)
	var dels, delDirs []int64
	var firstErr error
	flush := func() {
		if firstErr == nil && len(batch)+len(dels) > 0 {
			if err := r.flush(ctx, conn.Conn(), batch, dels); err != nil {
				firstErr = err
				slog.Error("batch write failed", "err", err)
			} else {
				for _, t := range batch {
					r.pending.done(t.folderID)
				}
				for _, id := range delDirs {
					r.pending.done(id)
				}
			}
		}
		batch, dels, delDirs = batch[:0], dels[:0], delDirs[:0]
		if firstErr == nil && ctx.Err() == nil {
			if err := r.storePending(ctx); err != nil { // they stay pending and are read once more
				slog.Warn("finished dirs not marked", "err", err)
			}
		}
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case it, ok := <-r.writes:
			if !ok {
				flush()
				return firstErr
			}
			if it.rec != nil {
				batch = append(batch, it.rec)
			} else {
				dels, delDirs = append(dels, it.deleteID), append(delDirs, it.folderID)
			}
			if len(batch) >= s.cfg.BatchSize || len(dels) >= s.cfg.BatchSize {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}

func (r *run) flush(ctx context.Context, conn *pgx.Conn, batch []*trackRecord, dels []int64) error {
	var added, updated int64
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if len(batch) > 0 {
			_, err := tx.CopyFrom(ctx, pgx.Identifier{"scan_tracks"}, copyCols, pgx.CopyFromSlice(len(batch), func(i int) ([]any, error) {
				t := batch[i]
				return []any{
					t.folderID, t.root, t.filename, t.fileSort, t.size, t.mtime, t.format, nz32(t.durationMs), nz32(t.bitrate),
					nz32(t.sampleRate), nz16(t.bitDepth), nz16(t.channels), t.title, nullStr(t.artist), nullStr(t.album),
					nullStr(t.albumArtist), nullStr(t.genre), nullStr(t.label), nz16(t.year), nz16(t.trackNo),
					nz16(t.discNo), t.sortKey, t.searchText,
				}, nil
			}))
			if err != nil {
				return fmt.Errorf("copy: %w", err)
			}
			if err := tx.QueryRow(ctx, mergeStaging).Scan(&added, &updated); err != nil {
				return fmt.Errorf("merge: %w", err)
			}
		}
		if len(dels) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM tracks WHERE id = ANY($1)`, dels); err != nil {
				return fmt.Errorf("delete: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.s.c.added.Add(added)
	r.s.c.updated.Add(updated)
	r.s.c.removed.Add(int64(len(dels)))
	return nil
}

func nz32(v int32) any {
	if v == 0 {
		return nil
	}
	return v
}

func nz16(v int16) any {
	if v == 0 {
		return nil
	}
	return v
}
