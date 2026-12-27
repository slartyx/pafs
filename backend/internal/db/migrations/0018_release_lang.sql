-- Language of a release from its scene name (-DE-, -FI-, …, internal/release.Lang); NULL: no tag
-- (English or no vocals). Set by the scanner and the reparse; releases indexed before this are
-- filled once at startup (db.BackfillLang, recorded in backfills).
ALTER TABLE folders ADD COLUMN lang text;
CREATE INDEX releases_lang_idx ON folders (lang) WHERE is_release;
-- the generator filters releases by year
CREATE INDEX releases_year_idx ON folders (rel_year) WHERE is_release;

-- One-time data fills done in Go at startup, by name.
CREATE TABLE backfills (
    name    text PRIMARY KEY,
    done_at timestamptz NOT NULL DEFAULT now()
);
