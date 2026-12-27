-- The online cover search cleans the title now (no label, catalog number or format: "Hydro Vinyl",
-- "Hydro-(Shitkatapult)" -> "Hydro") and asks Discogs by free text as well: releases nothing was
-- found for get one more online search ('' = nothing on the share, so the shares are not read).
UPDATE folders SET cover = '' WHERE cover = 'none';
