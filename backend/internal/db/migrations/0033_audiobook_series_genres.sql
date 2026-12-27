-- The genre of an audiobook series (or author) set by hand by an admin: it wins over everything
-- the server works out (api/metadata.go), for every book of the series, also the ones added later.
CREATE TABLE audiobook_series_genres (
    series_key text PRIMARY KEY, -- as api/audiobooks.go seriesKey makes it ("diedreifragezeichen")
    genre      text NOT NULL CHECK (genre <> ''),
    set_by     text NOT NULL DEFAULT '',
    set_at     timestamptz NOT NULL DEFAULT now()
);
