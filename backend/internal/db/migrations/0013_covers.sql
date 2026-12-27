-- Cover of a release, looked up the first time it is shown (not by the scan):
-- NULL = not looked for yet, '' = none found, 'file:<root index>/<file name>' = image in the folder,
-- 'tag:<track id>' = picture embedded in that track. A scan that sees the folder change resets it.
ALTER TABLE folders ADD COLUMN cover text;
