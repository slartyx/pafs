-- Covers an admin added by hand (a file, a pasted image or an image URL), already scaled like any
-- other cover. folders.cover = 'upload:<n>' points here; kept here (not only in the cache) so a
-- cleared cache or a changed release dir does not lose them.
CREATE TABLE cover_uploads (
    folder_id  bigint PRIMARY KEY REFERENCES folders(id) ON DELETE CASCADE,
    data       bytea NOT NULL,
    source     text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    created_by text
);
