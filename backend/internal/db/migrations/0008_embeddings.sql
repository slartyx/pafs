-- AI music search. One table per model, so other models (e.g. MAEST, 768 values) can be added
-- next to CLAP later without touching this one. file_size/file_mtime: the file as it was when
-- the vector was computed; a changed file is computed again.
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE emb_clap (
    track_id    bigint PRIMARY KEY REFERENCES tracks(id) ON DELETE CASCADE,
    file_size   bigint NOT NULL,
    file_mtime  timestamptz NOT NULL,
    model       text NOT NULL,
    computed_at timestamptz NOT NULL DEFAULT now(),
    v           vector(512) NOT NULL
);
CREATE INDEX emb_clap_hnsw ON emb_clap USING hnsw (v vector_cosine_ops);

-- files the embedder could not use (unreadable, undecodable); skipped until the file changes
CREATE TABLE emb_failures (
    track_id   bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    model      text NOT NULL,
    file_size  bigint NOT NULL,
    file_mtime timestamptz NOT NULL,
    message    text NOT NULL,
    failed_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (track_id, model)
);
