-- What the online lookup (iTunes) said about the genre of an audiobook: its genre text, '' when it
-- found nothing; genre_online_at NULL = not asked yet (or the lookup failed). The genre of an
-- audiobook is worked out from the tags, the [ZS] genre, the names and this (api/metadata.go), never
-- from the genre stored before, so a wrong guess does not confirm itself on the next run.
ALTER TABLE folders ADD COLUMN genre_online text;
ALTER TABLE folders ADD COLUMN genre_online_at timestamptz;

-- 0.5.9 kept the worked out genre of audiobooks in genre_hint, the genre of the [ZS] dir. It is no
-- source of its own then: cleared, the next full scan reads the [ZS] dirs again.
UPDATE folders f SET genre_hint = NULL FROM libraries lb
WHERE lb.id = f.library_id AND lb.kind = 'audiobook' AND f.genre_hint IS NOT NULL;
