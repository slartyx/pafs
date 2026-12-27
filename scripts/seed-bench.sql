-- Fills an EMPTY, migrated database with synthetic data for search and pagination benchmarks:
-- 1 library, 500 label folders, 100,000 releases, 1,000,000 tracks.
--   pafs migrate   (with PAFS_DATABASE_URL pointing at the bench database)
--   psql -f scripts/seed-bench.sql
-- Like the scanner's first import, the trigram indexes are built after the bulk insert.
\timing on
SET synchronous_commit = off;
SET maintenance_work_mem = '512MB';

-- vocabulary: 1600 two-syllable + some three-syllable pseudo words
CREATE TEMP TABLE wa AS
WITH syl AS (SELECT unnest(ARRAY['ka','lo','mi','ne','ru','sa','ti','vo','ber','dan','fel','gor','han','jor',
  'kel','lan','mor','nis','par','quin','ros','sten','tor','ul','var','wen','xi','yan','zor','al','bri','cor','dex','eon',
  'fla','gri','hol','ist','jun','kra']) AS s)
SELECT array_agg(w ORDER BY w) AS a, count(*)::int AS c FROM (
  SELECT initcap(x.s || y.s) AS w FROM syl x CROSS JOIN syl y
  UNION SELECT initcap(x.s || y.s || z.s) FROM syl x CROSS JOIN syl y CROSS JOIN syl z WHERE (hashtext(x.s || y.s || z.s) % 20) = 0
) t;
SELECT c AS words FROM wa;

DROP INDEX IF EXISTS tracks_search_trgm;
DROP INDEX IF EXISTS folders_search_trgm;

INSERT INTO libraries (name, root, label_dirs) VALUES ('Bench', '/bench', true);
INSERT INTO folders (library_id, parent_id, path, name, sort_name, search_text, depth, dir_mtime, seen_scan, has_audio, child_count, dir_count)
VALUES (1, NULL, '', 'Bench', 'bench', 'bench', 0, now(), 1, true, 500, 500);

INSERT INTO labels (name, name_key, sort_name, search_text, code, release_count)
SELECT n || ' Records', 'l' || i, lower(n), lower(n || ' records'), upper(left(a[1 + abs(hashint8(i)) % c], 3)) || i, 200
FROM generate_series(1, 500) i CROSS JOIN wa
CROSS JOIN LATERAL (SELECT a[1 + abs(hashint8(i)) % c] || ' ' || a[1 + abs(hashint8(i + 7000)) % c] AS n) x;

INSERT INTO folders (library_id, parent_id, path, name, sort_name, search_text, depth, dir_mtime, seen_scan, has_audio, child_count)
SELECT 1, 1, d, d, lower(d), lower(replace(d, '_', ' ')), 1, now() - (l.id || ' days')::interval, 1, true, 200
FROM labels l CROSS JOIN LATERAL (SELECT replace(replace(l.name, ' Records', ''), ' ', '_') || '_(' || l.code || ')' AS d) x;

INSERT INTO artists (name, name_key, sort_name, search_text, release_count)
SELECT n, 'a' || i, lower(n), lower(n), 3
FROM generate_series(1, 33000) i CROSS JOIN wa
CROSS JOIN LATERAL (SELECT a[1 + abs(hashint8(i * 13)) % c] || ' ' || a[1 + abs(hashint8(i * 17)) % c] AS n) x;

-- 100,000 releases, 200 per label (ids precomputed so every join below is an equality hash join)
CREATE TEMP TABLE rel AS
SELECT r, (1 + (r - 1) / 200)::bigint AS label_id, (1 + abs(hashint8(r)) % 33000)::bigint AS artist_id,
       a[1 + abs(hashint8(r * 31)) % c] || '_' || a[1 + abs(hashint8(r * 37)) % c] AS t
FROM generate_series(1, 100000) r CROSS JOIN wa;
CREATE TEMP TABLE labeldir AS
SELECT l.id AS label_id, f.id AS folder_id, f.path FROM labels l JOIN folders f ON f.depth = 1 AND f.path = replace(replace(l.name, ' Records', ''), ' ', '_') || '_(' || l.code || ')';
ANALYZE rel; ANALYZE labeldir;

INSERT INTO folders (library_id, parent_id, path, name, sort_name, search_text, depth, dir_mtime, seen_scan, has_audio,
  is_release, track_count, rel_tracks, rel_duration_ms, rel_size, formats, bitrate_kbps, rel_artist, rel_title, catno,
  rel_source, rel_year, rel_group, artist_id, label_id, label_source, added_at)
SELECT 1, ld.folder_id, ld.path || '/' || nm, nm, lower(nm), lower(replace(nm, '_', ' ')), 2,
       now() - (rel.r || ' minutes')::interval, 1, true, true, 10, 10, 3000000, 90000000, 1, 320,
       ar.name, replace(rel.t, '_', ' '), l.code || rel.r, 'WEB', 1990 + (rel.r % 36), 'GRP', ar.id, l.id, 1,
       now() - (rel.r || ' minutes')::interval
FROM rel
JOIN labels l ON l.id = rel.label_id
JOIN labeldir ld ON ld.label_id = rel.label_id
JOIN artists ar ON ar.id = rel.artist_id
CROSS JOIN LATERAL (SELECT replace(ar.name, ' ', '_') || '-' || rel.t || '-(' || l.code || rel.r || ')-WEB-' || (1990 + (rel.r % 36)) || '-GRP' AS nm) n;

-- 1,000,000 tracks. Words come from an indexed table via hash joins: subscripting the big
-- array per row would detoast it a million times.
\i /tmp/seed-bench-tracks.sql

CREATE INDEX tracks_search_trgm ON tracks USING gin (search_text gin_trgm_ops);
CREATE INDEX folders_search_trgm ON folders USING gin (search_text gin_trgm_ops) WHERE has_audio;
VACUUM ANALYZE;
SELECT (SELECT count(*) FROM folders) AS folders, (SELECT count(*) FROM tracks) AS tracks,
       pg_size_pretty(pg_database_size(current_database())) AS db_size,
       pg_size_pretty(pg_relation_size('tracks_search_trgm')) AS trgm_index;
