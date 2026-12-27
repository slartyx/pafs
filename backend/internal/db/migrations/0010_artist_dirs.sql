-- Artist libraries: the first level below the roots are artist folders (art/The_Doors/<release>).
ALTER TABLE libraries ADD COLUMN artist_dirs boolean NOT NULL DEFAULT false;
-- 1 = the release's artist comes from its artist folder (tags then only change the shown name)
ALTER TABLE folders ADD COLUMN artist_source smallint;

-- Zipscript dirs of the FTP ("-[100%]-[… 46 tracks - Rock 2007 201kbps]-[race won by …]-") carry the
-- genre; from now on the scanner reads them like the [ZS] dirs instead of indexing them as folders.
-- Fill the hint for releases whose zipscript dir is already in the index.
UPDATE folders p SET genre_hint = trim(substring(c.name from 'tracks? - ([^\]]*) (?:19|20)[0-9][0-9]'))
FROM folders c
WHERE c.parent_id = p.id AND c.name LIKE '-[100\%]-[%' AND p.genre_hint IS NULL
	AND substring(c.name from 'tracks? - ([^\]]*) (?:19|20)[0-9][0-9]') IS NOT NULL;
