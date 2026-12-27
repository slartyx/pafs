-- "stop" for a scan that runs in another process: it polls this flag with its progress.
ALTER TABLE scan_runs ADD COLUMN cancel_requested boolean NOT NULL DEFAULT false;
