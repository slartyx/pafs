-- live progress of a running scan, so any process (server or "pafs scan") can show it
ALTER TABLE scan_runs ADD COLUMN phase text;
ALTER TABLE scan_runs ADD COLUMN current_path text;
ALTER TABLE scan_runs ADD COLUMN updated_at timestamptz;
