-- files and folders a scan could not read (network error, timeout), shown in the settings
CREATE TABLE scan_problems (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    scan_id    bigint NOT NULL REFERENCES scan_runs(id) ON DELETE CASCADE,
    path       text   NOT NULL,
    message    text   NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX scan_problems_scan_idx ON scan_problems (scan_id, id);
