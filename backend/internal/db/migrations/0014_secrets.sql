-- Server-side secrets, created on first use: "stream_key" signs the stream URLs handed to cast
-- devices (they cannot send the session cookie).
CREATE TABLE secrets (
    name       text PRIMARY KEY,
    value      bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
