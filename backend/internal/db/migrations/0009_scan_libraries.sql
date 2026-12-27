-- A scan can cover selected libraries only; NULL = all enabled libraries.
ALTER TABLE scan_runs ADD COLUMN libraries text;
