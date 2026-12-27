-- A wanted entry can belong to the playlist its list import made: the playlist shows what of its
-- list is still missing (and what a scan brought in since).
ALTER TABLE wanted ADD COLUMN playlist_id bigint REFERENCES playlists(id) ON DELETE SET NULL;
CREATE INDEX wanted_playlist_idx ON wanted (playlist_id) WHERE playlist_id IS NOT NULL;
