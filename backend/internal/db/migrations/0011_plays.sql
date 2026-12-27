-- Listening history: one row per play (a track counts after 30 s or half its length).
CREATE TABLE plays (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id   bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    track_id  bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    played_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX plays_user_idx  ON plays (user_id, played_at DESC);
CREATE INDEX plays_time_idx  ON plays (played_at);
CREATE INDEX plays_track_idx ON plays (track_id);
