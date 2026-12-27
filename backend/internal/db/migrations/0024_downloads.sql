-- Downloads of tracks and releases (zip): allowed per user (admins always), every download is logged
-- so too many in a short time ban the user from downloading for a while.
ALTER TABLE users ADD COLUMN can_download boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN download_ban_until timestamptz;

CREATE TABLE downloads (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind       text   NOT NULL CHECK (kind IN ('track', 'release')),
    folder_id  bigint,
    track_id   bigint,
    bytes      bigint NOT NULL DEFAULT 0,
    started_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX downloads_user_idx ON downloads (user_id, started_at DESC);
