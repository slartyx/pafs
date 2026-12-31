-- Deleting an artist or label looks for the folders that refer to it. The other indexes on these
-- columns only hold releases, so every single one read the whole table: a scan that removed 25,000
-- unused artists spent more than 20 minutes on it.
CREATE INDEX folders_artist_fk_idx ON folders (artist_id) WHERE artist_id IS NOT NULL;
CREATE INDEX folders_label_fk_idx ON folders (label_id) WHERE label_id IS NOT NULL;
