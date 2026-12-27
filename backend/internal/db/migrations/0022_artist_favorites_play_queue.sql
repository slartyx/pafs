-- Favorite artists (in pafs and starred from Subsonic apps). An artist without releases is removed
-- by the scan, and its favorites with it.
CREATE TABLE fav_artists (
    user_id    bigint NOT NULL REFERENCES users(id)   ON DELETE CASCADE,
    artist_id  bigint NOT NULL REFERENCES artists(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, artist_id)
);
CREATE INDEX fav_artists_recent_idx ON fav_artists (user_id, created_at DESC, artist_id DESC);
CREATE INDEX fav_artists_artist_idx ON fav_artists (artist_id);

-- The play queue a Subsonic app saves (savePlayQueue), to go on with it on another device: the
-- tracks in order, the current one and the position in it.
CREATE TABLE play_queues (
    user_id     bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    track_ids   bigint[] NOT NULL,
    current_id  bigint,
    position_ms bigint NOT NULL DEFAULT 0,
    changed_at  timestamptz NOT NULL DEFAULT now(),
    changed_by  text NOT NULL DEFAULT ''
);
