-- Signed links (?st=, for cast devices) carry the epoch of their user; a new password raises it, so
-- the links issued before stop working. Links without an epoch (of older versions) count as 0.
ALTER TABLE users ADD COLUMN token_epoch integer NOT NULL DEFAULT 0;
