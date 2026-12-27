-- Playlists per user. rules NULL: a static playlist, its tracks are in playlist_tracks in their
-- order. rules set: a smart playlist, the filters of the generator (internal/api/generator.go);
-- every play draws its tracks anew.
CREATE TABLE playlists (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name       text   NOT NULL,
    rules      jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT playlists_name_uq UNIQUE (user_id, name)
);
CREATE INDEX playlists_user_idx ON playlists (user_id, updated_at DESC, id DESC);

-- A track that is removed from the index (deleted, renamed, moved) drops out of its playlists.
CREATE TABLE playlist_tracks (
    playlist_id bigint NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
    position    int    NOT NULL,
    track_id    bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    PRIMARY KEY (playlist_id, position)
);
CREATE INDEX playlist_tracks_track_idx ON playlist_tracks (track_id);
