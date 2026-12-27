-- A library can have several roots (e.g. two label shares shown as one "merged" library):
-- folders with the same relative path are one folder, every track remembers its root.
ALTER TABLE libraries ADD COLUMN roots text[];
UPDATE libraries SET roots = ARRAY[root];
ALTER TABLE libraries ALTER COLUMN roots SET NOT NULL;

ALTER TABLE tracks ADD COLUMN root_idx smallint NOT NULL DEFAULT 0;
ALTER TABLE tracks DROP CONSTRAINT tracks_file_uq;
ALTER TABLE tracks ADD CONSTRAINT tracks_file_uq UNIQUE (folder_id, root_idx, filename);

-- genre from the zipscript dir "[ZS] - ( 85MB 5F - COMPLETE - House 2019 ) - [ZS]", used when no tag has one
ALTER TABLE folders ADD COLUMN genre_hint text;

CREATE INDEX releases_genre_idx ON folders (genre, sort_name, id) WHERE is_release;
CREATE INDEX folders_children_genre_idx ON folders (parent_id, genre) WHERE is_release;
