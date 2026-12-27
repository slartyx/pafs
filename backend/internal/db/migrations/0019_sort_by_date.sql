-- Every list can be sorted by the date of the dir (newest first): keyset indexes for the release
-- lists, and for artists and labels the date of their newest release (kept by the scanner with
-- the release counts).
CREATE INDEX releases_date_idx        ON folders (dir_mtime DESC, id DESC) WHERE is_release;
CREATE INDEX releases_genre_date_idx  ON folders (genre, dir_mtime DESC, id DESC) WHERE is_release;
CREATE INDEX releases_artist_date_idx ON folders (artist_id, dir_mtime DESC, id DESC) WHERE is_release;
CREATE INDEX releases_label_date_idx  ON folders (label_id, dir_mtime DESC, id DESC) WHERE is_release;

ALTER TABLE artists ADD COLUMN latest_at timestamptz NOT NULL DEFAULT 'epoch';
ALTER TABLE labels  ADD COLUMN latest_at timestamptz NOT NULL DEFAULT 'epoch';
UPDATE artists a SET latest_at = c.d
FROM (SELECT artist_id, max(dir_mtime) AS d FROM folders WHERE is_release AND artist_id IS NOT NULL GROUP BY artist_id) c
WHERE c.artist_id = a.id;
UPDATE labels l SET latest_at = c.d
FROM (SELECT label_id, max(dir_mtime) AS d FROM folders WHERE is_release AND label_id IS NOT NULL GROUP BY label_id) c
WHERE c.label_id = l.id;
CREATE INDEX artists_date_idx ON artists (latest_at DESC, id DESC) WHERE release_count > 0;
CREATE INDEX labels_date_idx  ON labels (latest_at DESC, id DESC) WHERE release_count > 0;
