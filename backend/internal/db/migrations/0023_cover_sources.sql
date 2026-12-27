-- The online cover search asks more sources now (Deezer, iTunes, Discogs, MusicBrainz release groups and
-- catalog numbers): releases nothing was found for get one more online search. '' = nothing on the share,
-- online search open, so the shares are not read again for them.
UPDATE folders SET cover = '' WHERE cover = 'none';
