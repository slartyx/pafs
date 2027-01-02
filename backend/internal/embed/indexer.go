package embed

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Options of one indexing run. The brakes are the same idea as the scanner's: few reads per
// second, a time limit per read, and a stop when the share keeps hanging.
type Options struct {
	Limit     int           // tracks to do, 0 = all that need a vector
	Sample    bool          // random tracks across the collection (test run) instead of id order
	PerSec    float64       // excerpt reads per second
	Excerpt   time.Duration // audio per track
	IOTimeout time.Duration // per read
	MaxHung   int           // stop after this many timed-out reads
	Hours     string        // "1-7" = only between 01:00 and 06:59; empty = any time
}

type Stats struct {
	Done, Failed int64
	Bytes        int64
	Audio        float64       // seconds of audio embedded
	Read         time.Duration // summed time in share reads
	Decode       time.Duration // summed embedder decode time
	Infer        time.Duration // summed model time
	Wall         time.Duration
	Stopped      string // why the run ended early, if it did
}

var (
	ErrShareHung = errors.New("stopped: the share stopped answering (too many timeouts)")
	ErrHours     = errors.New("stopped: outside the allowed hours (EMBED_HOURS)")
	errTimeout   = errors.New("no answer from the share (timeout)")
	errUnusable  = errors.New("the embedder gives no usable answers")
)

type job struct {
	id         int64
	path       string
	format     int16
	size       int64
	mtime      time.Time
	durMs      int
	kbps       int
	data       []byte
	readTime   time.Duration
	readFailed error
}

type Indexer struct {
	pool   *pgxpool.Pool
	client *Client
	opt    Options

	unusable atomic.Int32 // unusable answers in a row
}

func NewIndexer(pool *pgxpool.Pool, client *Client, opt Options) *Indexer {
	return &Indexer{pool: pool, client: client, opt: opt}
}

// InHours reports whether now is inside "from-to" (hours, to exclusive; "22-6" wraps midnight).
func InHours(spec string, now time.Time) (bool, error) { return inHours(spec, now) }

func inHours(spec string, now time.Time) (bool, error) {
	if spec == "" {
		return true, nil
	}
	a, b, ok := strings.Cut(spec, "-")
	from, e1 := strconv.Atoi(strings.TrimSpace(a))
	to, e2 := strconv.Atoi(strings.TrimSpace(b))
	if !ok || e1 != nil || e2 != nil || from < 0 || from > 23 || to < 0 || to > 24 {
		return false, fmt.Errorf("EMBED_HOURS: expected e.g. 1-7, got %q", spec)
	}
	h := now.Hour()
	if from <= to {
		return h >= from && h < to, nil
	}
	return h >= from || h < to, nil
}

const candidates = `
SELECT t.id, coalesce(lb.roots[t.root_idx + 1], lb.root), f.path, t.filename, t.format, t.size, t.mtime,
	coalesce(t.duration_ms, 0), coalesce(t.bitrate_kbps, 0)
FROM tracks t
JOIN folders f ON f.id = t.folder_id
JOIN libraries lb ON lb.id = f.library_id
LEFT JOIN emb_clap e ON e.track_id = t.id
LEFT JOIN emb_failures x ON x.track_id = t.id AND x.model = 'clap'
WHERE lb.enabled AND lb.kind = 'music'
	AND (e.track_id IS NULL OR e.file_size <> t.size OR e.file_mtime <> t.mtime OR e.model <> $1)
	AND (x.track_id IS NULL OR x.file_size <> t.size OR x.file_mtime <> t.mtime)
	AND t.id > $2`

func (ix *Indexer) next(ctx context.Context, after int64, n int) ([]job, error) {
	q := candidates + ` ORDER BY t.id LIMIT $3`
	if ix.opt.Sample {
		q = candidates + ` ORDER BY random() LIMIT $3`
	}
	rows, err := ix.pool.Query(ctx, q, Model, after, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []job
	for rows.Next() {
		var j job
		var root, dir, name string
		if err := rows.Scan(&j.id, &root, &dir, &name, &j.format, &j.size, &j.mtime, &j.durMs, &j.kbps); err != nil {
			return nil, err
		}
		j.path = filepath.Join(root, filepath.FromSlash(dir), name)
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// Run computes vectors for tracks that have none (or whose file changed). It holds the scan
// lock, so it never reads from the shares at the same time as a scan.
func (ix *Indexer) Run(ctx context.Context) (st Stats, err error) {
	start := time.Now()
	defer func() { st.Wall = time.Since(start) }()
	if _, err := inHours(ix.opt.Hours, start); err != nil {
		return st, err
	}
	if _, err := ix.client.Health(ctx); err != nil {
		return st, err
	}
	conn, err := ix.pool.Acquire(ctx)
	if err != nil {
		return st, err
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(7231002)`).Scan(&locked); err != nil {
		return st, err
	}
	if !locked {
		return st, errors.New("a scan or another indexing run is active")
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(7231002)`)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	read := make(chan job, 4)
	var hung atomic.Int64
	var mu sync.Mutex // guards st

	// reader: the only goroutine touching the share, one excerpt at a time at PerSec
	go func() {
		defer close(read)
		tick := time.NewTicker(time.Duration(float64(time.Second) / ix.opt.PerSec))
		defer tick.Stop()
		var after int64
		left := ix.opt.Limit
		for {
			n := 500
			if left > 0 {
				n = min(n, left)
			}
			jobs, err := ix.next(ctx, after, n)
			if err != nil {
				cancel(err)
				return
			}
			if len(jobs) == 0 {
				return
			}
			for _, j := range jobs {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
				if ok, _ := inHours(ix.opt.Hours, time.Now()); !ok {
					cancel(ErrHours)
					return
				}
				t0 := time.Now()
				j.data, j.readFailed = ix.readWithBrakes(j)
				j.readTime = time.Since(t0)
				if errors.Is(j.readFailed, errTimeout) {
					if n := hung.Add(1); ix.opt.MaxHung > 0 && n >= int64(ix.opt.MaxHung) {
						cancel(ErrShareHung)
						return
					}
					slog.Warn("embed: share read timed out", "path", j.path)
				}
				select {
				case read <- j:
				case <-ctx.Done():
					return
				}
				after = j.id
			}
			if ix.opt.Sample { // a random sample is one batch
				return
			}
			if left > 0 {
				if left -= len(jobs); left <= 0 {
					return
				}
			}
		}
	}()

	// embedders: two, so decoding one excerpt overlaps with the model working on the other
	var wg sync.WaitGroup
	progress := time.NewTicker(15 * time.Second)
	defer progress.Stop()
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range read {
				if ctx.Err() != nil {
					continue // drain
				}
				err := ix.embedOne(ctx, j, &st, &mu)
				if err != nil {
					cancel(err) // the embedder itself failed (down, 5xx): no point going on
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for {
		select {
		case <-done:
			if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
				st.Stopped = cause.Error()
				if !errors.Is(cause, ErrHours) && !errors.Is(cause, ErrShareHung) {
					return st, cause
				}
			}
			return st, nil
		case <-progress.C:
			mu.Lock()
			slog.Info("embed progress", "done", st.Done, "failed", st.Failed, "MB", st.Bytes>>20,
				"perTrack", (time.Since(start) / time.Duration(max(st.Done+st.Failed, 1))).Round(time.Millisecond))
			mu.Unlock()
		}
	}
}

// readWithBrakes reads one excerpt with the IO time limit; other errors get one retry after 2 s
// (SMB drops out now and then), missing files and timeouts are not retried.
func (ix *Indexer) readWithBrakes(j job) ([]byte, error) {
	try := func() ([]byte, error) {
		type res struct {
			b   []byte
			err error
		}
		ch := make(chan res, 1)
		go func() {
			b, err := readExcerpt(j.path, j.format, j.size, j.durMs, j.kbps, ix.opt.Excerpt)
			ch <- res{b, err}
		}()
		if ix.opt.IOTimeout <= 0 {
			r := <-ch
			return r.b, r.err
		}
		t := time.NewTimer(ix.opt.IOTimeout)
		defer t.Stop()
		select {
		case r := <-ch:
			return r.b, r.err
		case <-t.C:
			return nil, errTimeout
		}
	}
	b, err := try()
	if err != nil && !errors.Is(err, errTimeout) && !errors.Is(err, errNotFLAC) && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) {
		time.Sleep(2 * time.Second)
		b, err = try()
	}
	return b, err
}

// embedderWaits: the pauses before asking the embedder again after a connection error or a 5xx
// (a hiccup of the docker port, the model busy). The excerpt is in memory: no new share read.
var embedderWaits = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute}

// maxUnusable: so many unusable answers in a row are the embedder's fault, not the tracks'. The run
// ends then instead of marking the whole collection as failed.
const maxUnusable = 20

// audioRetry asks the embedder for an excerpt's vector; only when it stays unreachable for about
// two minutes does the error end the run.
func audioRetry(ctx context.Context, c *Client, data []byte) (AudioResult, error) {
	for i := 0; ; i++ {
		r, err := c.Audio(ctx, data)
		if err == nil || BadInput(err) || ctx.Err() != nil || i >= len(embedderWaits) {
			return r, err
		}
		slog.Warn("embed: embedder failed, trying again", "err", err, "in", embedderWaits[i])
		select {
		case <-ctx.Done():
			return r, err
		case <-time.After(embedderWaits[i]):
		}
	}
}

func (ix *Indexer) embedOne(ctx context.Context, j job, st *Stats, mu *sync.Mutex) error {
	fail := func(msg string) error {
		mu.Lock()
		st.Failed++
		mu.Unlock()
		slog.Warn("embed: track skipped", "path", j.path, "err", msg)
		_, err := ix.pool.Exec(ctx, `
			INSERT INTO emb_failures (track_id, model, file_size, file_mtime, message) VALUES ($1, 'clap', $2, $3, $4)
			ON CONFLICT (track_id, model) DO UPDATE SET file_size = $2, file_mtime = $3, message = $4, failed_at = now()`,
			j.id, j.size, j.mtime, msg)
		return err
	}
	if j.readFailed != nil {
		return fail(j.readFailed.Error())
	}
	r, err := audioRetry(ctx, ix.client, j.data)
	if BadInput(err) {
		var e *Error
		if errors.As(err, &e) && e.unusable && ix.unusable.Add(1) >= maxUnusable {
			return errUnusable
		}
		return fail(err.Error())
	}
	if err != nil {
		return err
	}
	ix.unusable.Store(0)
	_, err = ix.pool.Exec(ctx, `
		WITH d AS (DELETE FROM emb_failures WHERE track_id = $1 AND model = 'clap')
		INSERT INTO emb_clap (track_id, file_size, file_mtime, model, v) VALUES ($1, $2, $3, $4, $5::vector)
		ON CONFLICT (track_id) DO UPDATE SET file_size = $2, file_mtime = $3, model = $4, v = $5::vector, computed_at = now()`,
		j.id, j.size, j.mtime, Model, Literal(r.Embedding))
	if err != nil {
		return err
	}
	mu.Lock()
	st.Done++
	st.Bytes += int64(len(j.data))
	st.Audio += r.Seconds
	st.Read += j.readTime
	st.Decode += time.Duration(r.DecodeMs) * time.Millisecond
	st.Infer += time.Duration(r.InferMs) * time.Millisecond
	mu.Unlock()
	return nil
}

// Coverage: how many tracks have a vector. The total comes from library_stats, which every scan
// rewrites: this is asked for every few seconds (settings > ai search) and every minute at night, and
// counting the tracks reads the whole table. They are only counted when the totals are not up to date:
// a library was never scanned, or the last scan died before it wrote them.
func Coverage(ctx context.Context, pool *pgxpool.Pool) (done, total, failed int64, err error) {
	var stale bool
	err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM emb_clap), coalesce(sum(st.tracks), 0)::bigint,
			(SELECT count(*) FROM emb_failures WHERE model = 'clap'),
			coalesce(bool_or(st.library_id IS NULL), false) OR EXISTS (SELECT 1 FROM scan_runs r
				WHERE r.status <> 'done' AND r.started_at > min(st.updated_at)
					AND (r.status <> 'running' OR coalesce(r.updated_at, r.started_at) < now() - interval '1 minute'))
		FROM libraries lb LEFT JOIN library_stats st ON st.library_id = lb.id
		WHERE lb.kind = 'music'`).Scan(&done, &total, &failed, &stale)
	if err == nil && stale {
		err = pool.QueryRow(ctx, `SELECT count(*) FROM tracks t JOIN folders f ON f.id = t.folder_id
			JOIN libraries lb ON lb.id = f.library_id WHERE lb.kind = 'music'`).Scan(&total)
	}
	return
}
