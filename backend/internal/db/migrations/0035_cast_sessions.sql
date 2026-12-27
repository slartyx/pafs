-- Running cast sessions: the devices play on while pafs restarts, and it picks them up again.
-- queue: the entries [{uid, trackId}]; state: what the device was handed and where it was. sid tells
-- the sessions of a device apart. The row goes when the session ends.
CREATE TABLE cast_sessions (
    device_id  text PRIMARY KEY,
    sid        text   NOT NULL,
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    queue      jsonb  NOT NULL,
    state      jsonb  NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
