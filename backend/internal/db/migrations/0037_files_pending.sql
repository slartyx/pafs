-- The date of a dir is stored before its files are read. When a scan stopped in between, the next
-- quick scans saw an unchanged dir and never read the missing files. files_pending says how many
-- more scans look at the files of a dir although its date is the same; 0 = everything is indexed.
ALTER TABLE folders ADD COLUMN files_pending smallint NOT NULL DEFAULT 0;
CREATE INDEX folders_pending_idx ON folders (library_id, path) WHERE files_pending > 0;
-- Dirs without any track may be left over from such a scan. Quick scans open them anyway, so one
-- more look at their files costs next to nothing.
UPDATE folders SET files_pending = 1 WHERE track_count = 0 AND NOT is_release;
