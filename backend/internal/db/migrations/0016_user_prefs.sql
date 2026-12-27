-- Per-user preferences that follow the user to every device: the theme (and the last dark theme
-- for the quick switch) and the playback quality a new browser starts with. Keys are checked by
-- the API (internal/api/prefs.go); unknown keys never get in.
ALTER TABLE users ADD COLUMN prefs jsonb NOT NULL DEFAULT '{}';
