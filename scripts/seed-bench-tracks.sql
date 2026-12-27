-- Second half of seed-bench.sql (also runnable on its own after the folders exist):
-- 10 tracks per release = 1,000,000 tracks, then the trigram indexes.
\timing on
SET synchronous_commit = off;
SET maintenance_work_mem = '512MB';
SET work_mem = '256MB';

DROP TABLE IF EXISTS pg_temp.words;
CREATE TEMP TABLE words AS
WITH syl AS (SELECT unnest(ARRAY['ka','lo','mi','ne','ru','sa','ti','vo','ber','dan','fel','gor','han','jor',
  'kel','lan','mor','nis','par','quin','ros','sten','tor','ul','var','wen','xi','yan','zor','al','bri','cor','dex','eon',
  'fla','gri','hol','ist','jun','kra']) AS s)
SELECT (row_number() OVER (ORDER BY w))::int - 1 AS n, w FROM (
  SELECT initcap(x.s || y.s) AS w FROM syl x CROSS JOIN syl y
  UNION SELECT initcap(x.s || y.s || z.s) FROM syl x CROSS JOIN syl y CROSS JOIN syl z WHERE (hashtext(x.s || y.s || z.s) % 20) = 0
) t;
ALTER TABLE words ADD PRIMARY KEY (n);
ANALYZE words;

DROP INDEX IF EXISTS tracks_search_trgm;
DROP INDEX IF EXISTS folders_search_trgm;

CREATE TEMP TABLE tk AS
SELECT f.id AS folder_id, k,
       (abs(hashint8(f.id * 10 + k)) % (SELECT count(*) FROM words))::int AS w1,
       (abs(hashint8(f.id * 10 + k + 99)) % (SELECT count(*) FROM words))::int AS w2
FROM folders f CROSS JOIN generate_series(1, 10) k
WHERE f.is_release;
ANALYZE tk;

INSERT INTO tracks (folder_id, filename, file_sort, size, mtime, format, duration_ms, bitrate_kbps, sample_rate, title, artist,
  album, album_artist, year, track_no, sort_key, search_text)
SELECT f.id, fn, fn, 9000000, now(), 1, 300000, 320, 44100, title, f.rel_artist, f.rel_title, f.rel_artist, f.rel_year, tk.k,
       lower(f.rel_artist) || chr(31) || lower(title),
       lower(title || ' ' || f.rel_artist || ' ' || f.rel_title || ' ' || fn || ' ' || replace(f.name, '_', ' '))
FROM tk
JOIN folders f ON f.id = tk.folder_id
JOIN words a ON a.n = tk.w1
JOIN words b ON b.n = tk.w2
CROSS JOIN LATERAL (SELECT a.w || ' ' || b.w AS title) t
CROSS JOIN LATERAL (SELECT lpad(tk.k::text, 2, '0') || '-' || lower(replace(f.rel_artist, ' ', '_')) || '-' || lower(a.w) || '_' || lower(b.w) || '.mp3' AS fn) x;

CREATE INDEX tracks_search_trgm ON tracks USING gin (search_text gin_trgm_ops);
CREATE INDEX folders_search_trgm ON folders USING gin (search_text gin_trgm_ops) WHERE has_audio;
VACUUM ANALYZE;
SELECT (SELECT count(*) FROM folders) AS folders, (SELECT count(*) FROM tracks) AS tracks,
       pg_size_pretty(pg_database_size(current_database())) AS db_size,
       pg_size_pretty(pg_relation_size('tracks_search_trgm')) AS trgm_index;
