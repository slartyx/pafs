package scanner

import (
	"context"
	"fmt"
	"strings"

	"plainaudiofs/internal/release"
)

// Reparse reads the release names of a library again: after parser improvements or when its
// folder mode changed (artist folders on/off). It only works on the index, the shares are not
// touched. Title, catalog number, source, year and group always follow the name; the artist does
// in artist libraries (the folder) and where the old parse found none. An artist that came from
// the tags is kept. The language follows the name too. Labels are not touched.
func (s *Scanner) Reparse(ctx context.Context, libID int) (int, error) {
	if !s.running.CompareAndSwap(false, true) {
		return 0, ErrRunning
	}
	defer s.running.Store(false)
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(7231002)`).Scan(&locked); err != nil {
		return 0, err
	}
	if !locked {
		return 0, fmt.Errorf("%w (in another process)", ErrRunning)
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(7231002)`)

	var artistDirs bool
	if err := s.pool.QueryRow(ctx, `SELECT artist_dirs FROM libraries WHERE id = $1`, libID).Scan(&artistDirs); err != nil {
		return 0, err
	}
	s.artists.Clear()
	s.folderArtists.Clear()

	type rel struct {
		id           int64
		name, path   string
		depth        int
		oldArtist    *string
		artistSource *int16
	}
	rows, err := s.pool.Query(ctx, `SELECT id, name, path, depth, rel_artist, artist_source FROM folders
		WHERE library_id = $1 AND is_release`, libID)
	if err != nil {
		return 0, err
	}
	var list []rel
	for rows.Next() {
		var r rel
		if err := rows.Scan(&r.id, &r.name, &r.path, &r.depth, &r.oldArtist, &r.artistSource); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	for _, r := range list {
		info := release.Parse(r.name)
		var year any
		if info.Year > 0 {
			year = info.Year
		}
		fromFolder := r.artistSource != nil && *r.artistSource == artistFromFolder
		relArtist, artistID, artistSource := any(nil), any(nil), any(nil)
		switch {
		case artistDirs && r.depth >= 1:
			top, _, _ := strings.Cut(r.path, "/")
			folder := release.ArtistFolder(top)
			aid, err := s.folderArtistID(ctx, folder)
			if err != nil {
				return 0, err
			}
			name := info.Artist
			if name == "" {
				name = folder
			}
			relArtist, artistID, artistSource = name, aid, artistFromFolder
		case fromFolder || r.oldArtist == nil:
			// artist folders were switched off, or the old parse found no artist
			if info.Artist != "" {
				aid, err := s.artistID(ctx, info.Artist)
				if err != nil {
					return 0, err
				}
				relArtist, artistID = info.Artist, aid
			}
		default: // keep the artist (maybe from the tags)
			if _, err := tx.Exec(ctx, `UPDATE folders SET rel_title = $2, catno = $3, rel_source = $4, rel_year = $5, rel_group = $6,
				lang = $7 WHERE id = $1`, r.id, nullStr(info.Title), nullStr(info.Cat), nullStr(info.Source), year, nullStr(info.Group),
				nullStr(release.Lang(r.name))); err != nil {
				return 0, err
			}
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE folders SET rel_title = $2, catno = $3, rel_source = $4, rel_year = $5, rel_group = $6,
			rel_artist = $7, artist_id = $8, artist_source = $9, lang = $10 WHERE id = $1`,
			r.id, nullStr(info.Title), nullStr(info.Cat), nullStr(info.Source), year, nullStr(info.Group),
			relArtist, artistID, artistSource, nullStr(release.Lang(r.name))); err != nil {
			return 0, err
		}
	}
	for _, q := range []string{updateArtistCounts, deleteUnusedArtists} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(list), nil
}
