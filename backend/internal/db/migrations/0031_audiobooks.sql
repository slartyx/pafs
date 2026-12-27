-- Audiobook libraries: a library is either music or audiobooks. Audiobook releases stay out of the
-- music views (genres, releases, artists, labels, generator, history, ai); they have their own view
-- with a listening position per user.
ALTER TABLE libraries ADD COLUMN kind text NOT NULL DEFAULT 'music' CHECK (kind IN ('music', 'audiobook'));

-- release_count counts the music releases only (the artist lists show release_count > 0), book_count
-- the audiobooks of an author. An artist is removed when both are 0.
ALTER TABLE artists ADD COLUMN book_count int NOT NULL DEFAULT 0;

-- Where a user is in an audiobook (a release dir of an audiobook library, one long file or many
-- chapter files): the current track and the position in it. elapsed_ms is the time of all tracks
-- before it in album order plus position_ms, kept here so lists show the progress without a look
-- at the tracks. Subsonic bookmarks of audiobook tracks are these rows.
CREATE TABLE audiobook_progress (
    user_id     bigint NOT NULL REFERENCES users(id)   ON DELETE CASCADE,
    folder_id   bigint NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
    track_id    bigint REFERENCES tracks(id) ON DELETE SET NULL,
    position_ms bigint NOT NULL DEFAULT 0,
    elapsed_ms  bigint NOT NULL DEFAULT 0,
    is_finished boolean NOT NULL DEFAULT false,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    updated_by  text NOT NULL DEFAULT '', -- "web" or the name of the subsonic app
    PRIMARY KEY (user_id, folder_id)
);
CREATE INDEX audiobook_progress_recent_idx ON audiobook_progress (user_id, updated_at DESC)
    WHERE NOT is_finished AND elapsed_ms > 0;
CREATE INDEX audiobook_progress_folder_idx ON audiobook_progress (folder_id);
CREATE INDEX audiobook_progress_track_idx  ON audiobook_progress (track_id);
