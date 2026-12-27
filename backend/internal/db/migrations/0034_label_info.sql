-- Facts and logo of a label for label folders and label pages (MusicBrainz, Wikidata, Wikipedia,
-- Discogs), fetched the first time the label is shown, like release_info. ok = false: the sources
-- could not be asked, try again an hour later. logo: the image URL the logo is downloaded from, ''
-- when none was found.
CREATE TABLE label_info (
    label_id   bigint PRIMARY KEY REFERENCES labels(id) ON DELETE CASCADE,
    info       jsonb   NOT NULL,
    ok         boolean NOT NULL,
    logo       text    NOT NULL DEFAULT '',
    fetched_at timestamptz NOT NULL DEFAULT now()
);
