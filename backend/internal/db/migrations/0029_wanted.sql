-- The wanted list: releases (or tracks) a user is missing, e.g. from a list import. An entry is
-- open while both found_* are NULL; the API checks open entries against the collection and fills
-- them in. A found release or track that leaves the index makes the entry open again.
CREATE TABLE wanted (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id         bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    artist          text   NOT NULL,
    title           text   NOT NULL,
    entry_key       text   NOT NULL,
    source          text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    found_folder_id bigint REFERENCES folders(id) ON DELETE SET NULL,
    found_track_id  bigint REFERENCES tracks(id)  ON DELETE SET NULL,
    found_at        timestamptz,
    seen            boolean NOT NULL DEFAULT false,
    CONSTRAINT wanted_entry_uq UNIQUE (user_id, entry_key)
);
CREATE INDEX wanted_folder_idx ON wanted (found_folder_id) WHERE found_folder_id IS NOT NULL;
CREATE INDEX wanted_track_idx  ON wanted (found_track_id)  WHERE found_track_id IS NOT NULL;
