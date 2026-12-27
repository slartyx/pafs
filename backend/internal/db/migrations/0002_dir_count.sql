-- Visible subfolders that are not releases (label, year, month folders): the folder tree
-- only offers to expand a folder when it has some.
ALTER TABLE folders ADD COLUMN dir_count int NOT NULL DEFAULT 0;

WITH c AS (
    SELECT parent_id AS id, count(*)::int AS n FROM folders
    WHERE has_audio AND NOT is_release AND NOT is_disc AND parent_id IS NOT NULL GROUP BY parent_id
)
UPDATE folders f SET dir_count = c.n FROM c WHERE c.id = f.id;
