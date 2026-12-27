-- Totals per library for settings > system & statistics, written at the end of every scan (and
-- by Recount), so the page reads a handful of rows instead of summing a million tracks.
CREATE TABLE library_stats (
    library_id  int    PRIMARY KEY REFERENCES libraries(id) ON DELETE CASCADE,
    dirs        bigint NOT NULL DEFAULT 0, -- visible dirs (with audio below)
    releases    bigint NOT NULL DEFAULT 0,
    tracks      bigint NOT NULL DEFAULT 0,
    duration_ms bigint NOT NULL DEFAULT 0,
    size_bytes  bigint NOT NULL DEFAULT 0,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
