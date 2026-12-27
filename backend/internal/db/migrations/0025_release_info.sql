-- Facts about a release and its artist for the release view (MusicBrainz, Wikipedia, Last.fm),
-- fetched the first time the release is shown. ok = false: the sources could not be asked, try again
-- a day later; found nothing is ok with an empty info.
CREATE TABLE release_info (
    folder_id  bigint PRIMARY KEY REFERENCES folders(id) ON DELETE CASCADE,
    info       jsonb NOT NULL,
    ok         boolean NOT NULL,
    fetched_at timestamptz NOT NULL DEFAULT now()
);
