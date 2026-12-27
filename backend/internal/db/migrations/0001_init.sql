CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE TABLE libraries (
    id          int  GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        text NOT NULL UNIQUE,
    root        text NOT NULL,
    label_dirs  boolean NOT NULL DEFAULT false,
    position    int  NOT NULL DEFAULT 0,
    enabled     boolean NOT NULL DEFAULT true
);

CREATE TABLE labels (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name          text NOT NULL,
    name_key      text NOT NULL COLLATE "C",
    sort_name     text NOT NULL COLLATE "C",
    search_text   text NOT NULL,
    code          text,
    release_count int  NOT NULL DEFAULT 0,
    CONSTRAINT labels_key_uq UNIQUE (name_key)
);
CREATE INDEX labels_sort_idx  ON labels (sort_name, id) WHERE release_count > 0;
CREATE INDEX labels_name_trgm ON labels USING gin (search_text gin_trgm_ops);

CREATE TABLE artists (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name          text NOT NULL,
    name_key      text NOT NULL COLLATE "C",
    sort_name     text NOT NULL COLLATE "C",
    search_text   text NOT NULL,
    release_count int  NOT NULL DEFAULT 0,
    CONSTRAINT artists_key_uq UNIQUE (name_key)
);
CREATE INDEX artists_sort_idx  ON artists (sort_name, id) WHERE release_count > 0;
CREATE INDEX artists_name_trgm ON artists USING gin (search_text gin_trgm_ops);

CREATE TABLE folders (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    library_id      int    NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
    parent_id       bigint REFERENCES folders(id) ON DELETE CASCADE,
    path            text   NOT NULL COLLATE "C",
    name            text   NOT NULL,
    sort_name       text   NOT NULL COLLATE "C",
    search_text     text   NOT NULL,
    depth           smallint NOT NULL,
    dir_mtime       timestamptz NOT NULL,
    seen_scan       bigint NOT NULL,
    has_audio       boolean NOT NULL DEFAULT false,
    child_count     int    NOT NULL DEFAULT 0,
    track_count     int    NOT NULL DEFAULT 0,
    is_release      boolean NOT NULL DEFAULT false,
    is_disc         boolean NOT NULL DEFAULT false,
    rel_tracks      int    NOT NULL DEFAULT 0,
    rel_duration_ms bigint NOT NULL DEFAULT 0,
    rel_size        bigint NOT NULL DEFAULT 0,
    formats         smallint NOT NULL DEFAULT 0,
    bitrate_kbps    int,
    sample_rate     int,
    bit_depth       smallint,
    rel_artist      text,
    rel_title       text,
    catno           text,
    rel_source      text,
    rel_year        smallint,
    rel_group       text,
    genre           text,
    artist_id       bigint REFERENCES artists(id) ON DELETE SET NULL,
    label_id        bigint REFERENCES labels(id)  ON DELETE SET NULL,
    label_source    smallint,
    added_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT folders_path_uq UNIQUE (library_id, path)
);
CREATE UNIQUE INDEX folders_root_uq    ON folders (library_id) WHERE parent_id IS NULL;
CREATE INDEX folders_parent_idx        ON folders (parent_id);
CREATE INDEX folders_children_idx      ON folders (parent_id, sort_name, id) WHERE has_audio;
CREATE INDEX folders_children_date_idx ON folders (parent_id, dir_mtime DESC, id DESC) WHERE has_audio;
CREATE INDEX releases_name_idx         ON folders (sort_name, id) WHERE is_release;
CREATE INDEX releases_recent_idx       ON folders (added_at DESC, id DESC) WHERE is_release;
CREATE INDEX releases_artist_idx       ON folders (artist_id, sort_name, id) WHERE is_release;
CREATE INDEX releases_label_idx        ON folders (label_id, sort_name, id) WHERE is_release;
CREATE INDEX folders_sweep_idx         ON folders (library_id, seen_scan);
CREATE INDEX folders_search_trgm       ON folders USING gin (search_text gin_trgm_ops) WHERE has_audio;

CREATE TABLE tracks (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    folder_id     bigint NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
    filename      text   NOT NULL,
    file_sort     text   NOT NULL COLLATE "C",
    size          bigint NOT NULL,
    mtime         timestamptz NOT NULL,
    format        smallint NOT NULL,
    duration_ms   int,
    bitrate_kbps  int,
    sample_rate   int,
    bit_depth     smallint,
    channels      smallint,
    title         text   NOT NULL,
    artist        text,
    album         text,
    album_artist  text,
    genre         text,
    label         text,
    year          smallint,
    track_no      smallint,
    disc_no       smallint,
    sort_key      text   NOT NULL COLLATE "C",
    search_text   text   NOT NULL,
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT tracks_file_uq UNIQUE (folder_id, filename)
);
CREATE INDEX tracks_folder_idx  ON tracks (folder_id, file_sort, id);
CREATE INDEX tracks_sort_idx    ON tracks (sort_key, id);
CREATE INDEX tracks_search_trgm ON tracks USING gin (search_text gin_trgm_ops);

CREATE TABLE users (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username      text NOT NULL UNIQUE,
    password_hash text NOT NULL,
    is_admin      boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
    token_hash    bytea PRIMARY KEY,
    user_id       bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at    timestamptz NOT NULL
);
CREATE INDEX sessions_user_idx   ON sessions (user_id);
CREATE INDEX sessions_expiry_idx ON sessions (expires_at);

CREATE TABLE fav_folders (
    user_id    bigint NOT NULL REFERENCES users(id)   ON DELETE CASCADE,
    folder_id  bigint NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, folder_id)
);
CREATE INDEX fav_folders_recent_idx ON fav_folders (user_id, created_at DESC, folder_id DESC);
CREATE INDEX fav_folders_folder_idx ON fav_folders (folder_id);

CREATE TABLE fav_tracks (
    user_id    bigint NOT NULL REFERENCES users(id)  ON DELETE CASCADE,
    track_id   bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, track_id)
);
CREATE INDEX fav_tracks_recent_idx ON fav_tracks (user_id, created_at DESC, track_id DESC);
CREATE INDEX fav_tracks_track_idx  ON fav_tracks (track_id);

CREATE TABLE scan_runs (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    mode          text NOT NULL,
    started_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz,
    status        text NOT NULL DEFAULT 'running',
    dirs_seen     bigint NOT NULL DEFAULT 0,
    files_seen    bigint NOT NULL DEFAULT 0,
    files_added   bigint NOT NULL DEFAULT 0,
    files_updated bigint NOT NULL DEFAULT 0,
    files_removed bigint NOT NULL DEFAULT 0,
    dirs_removed  bigint NOT NULL DEFAULT 0,
    errors        bigint NOT NULL DEFAULT 0,
    message       text
);
