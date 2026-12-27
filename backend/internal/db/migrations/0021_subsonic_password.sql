-- The app password of Subsonic apps is now chosen by the user (settings > subsonic apps) instead of
-- generated, so it is no OpenSubsonic API key any more (an API key must name its user alone).
ALTER TABLE subsonic_keys DROP COLUMN key_hash;
