-- Subsonic / OpenSubsonic apps (Symfonium, Tempus, …) log in with an app password per user, not
-- with the login password: the Subsonic token scheme (t = md5(password + salt)) needs it in clear
-- on the server, so it is kept sealed with a server key (AES-GCM, secrets "subsonic_key"). It is
-- also the OpenSubsonic API key, found by its SHA-256 (key_hash).
CREATE TABLE subsonic_keys (
    user_id      bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    sealed       bytea NOT NULL,
    key_hash     bytea NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz
);
