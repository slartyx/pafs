-- (library_id, path) is already unique, and the root is path ''. The extra partial index made the
-- first scan of a merged library fail when two roots inserted the root folder at the same time:
-- ON CONFLICT (library_id, path) does not cover a second unique index.
DROP INDEX IF EXISTS folders_root_uq;
