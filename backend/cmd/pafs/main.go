// pafs is the server and command line of plain.audio.fs, a directory-first audio streaming server.
//
//	pafs [serve]                 HTTP server + scheduled scans (default)
//	pafs scan [MODE] [LIB]       one scan (quick|full|complete; all or only the named libraries), then exit
//	pafs migrate                 apply database migrations
//	pafs useradd NAME [-admin]   create a user (password from PAFS_PASSWORD)
//	pafs reparse [LIB]           read release names again (no share access)
//	pafs embed [test] [N]        AI search: analyse tracks (test = N random tracks, default 200)
//	pafs healthcheck             exit 0 if the local server answers /healthz (for Docker)
//	pafs version                 print the version
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/config"
	"plainaudiofs/internal/db"
	"plainaudiofs/internal/embed"
	"plainaudiofs/internal/scanner"
	"plainaudiofs/internal/version"
	"plainaudiofs/internal/web"
)

func main() {
	level := slog.LevelInfo
	if os.Getenv(config.Prefix+"LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "healthcheck":
		os.Exit(healthcheck())
	case "version", "-v", "--version":
		fmt.Println(version.Name, "v"+version.String())
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cmd, os.Args[min(2, len(os.Args)):]); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cmd string, args []string) error {
	if cmd == "serve" {
		slog.Info(version.Name + " v" + version.String() + " starting...")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	connectCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	pool, err := db.Connect(connectCtx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	if cmd == "migrate" {
		return nil
	}
	// server settings the admin changed in the web UI win over the environment
	if _, err := db.ApplySettings(ctx, pool, cfg); err != nil {
		return err
	}
	// a first import that was interrupted leaves the search indexes dropped
	if err := db.EnsureSearchIndexes(ctx, pool); err != nil {
		return err
	}
	// releases indexed before the language column: filled once from the index (no share access)
	if n, err := db.BackfillLang(ctx, pool); err != nil {
		return fmt.Errorf("language backfill: %w", err)
	} else if n > 0 {
		slog.Info("release languages filled in", "releases", n)
	}
	// PAFS_LIBRARIES only seeds an empty database; afterwards libraries are managed in the web UI
	if seeded, err := db.SeedLibraries(ctx, pool, cfg.Libraries); err != nil {
		return err
	} else if seeded {
		slog.Info("libraries created from PAFS_LIBRARIES", "count", len(cfg.Libraries))
	} else if len(cfg.Libraries) > 0 && os.Getenv(config.Prefix+"LIBRARIES") != "" {
		slog.Info("PAFS_LIBRARIES is ignored: libraries already exist and are managed in settings > libraries")
	}
	store := auth.NewStore(pool, cfg.SessionTTL)
	sc := scanner.New(cfg, pool)

	switch cmd {
	case "scan":
		mode := scanner.Quick
		if len(args) > 0 {
			switch m := scanner.Mode(args[0]); m {
			case scanner.Quick, scanner.Full, scanner.Complete:
				mode = m
				args = args[1:]
			}
		}
		// remaining arguments: library names (case-insensitive); none = all libraries
		var ids []int
		for _, name := range args {
			var id int
			if err := pool.QueryRow(ctx, `SELECT id FROM libraries WHERE lower(name) = lower($1)`, name).Scan(&id); err != nil {
				return fmt.Errorf("library %q not found", name)
			}
			ids = append(ids, id)
		}
		err := sc.Run(ctx, mode, ids...)
		if errors.Is(err, scanner.ErrCancelled) {
			fmt.Println("scan stopped by the user; what it read so far stays")
			return nil
		}
		return err
	case "useradd":
		if len(args) == 0 {
			return errors.New("usage: pafs useradd NAME [-admin] (password in PAFS_PASSWORD)")
		}
		pw := os.Getenv(config.Prefix + "PASSWORD")
		if pw == "" {
			return errors.New("set PAFS_PASSWORD")
		}
		admin := len(args) > 1 && strings.TrimLeft(args[1], "-") == "admin"
		u, err := store.CreateUser(ctx, args[0], pw, admin)
		if err != nil {
			return err
		}
		fmt.Printf("created user %s (id %d, admin %v)\n", u.Username, u.ID, u.IsAdmin)
		return nil
	case "reparse":
		// read the release names again (parser changes, folder mode) without touching the shares
		rows, err := pool.Query(ctx, `SELECT id, name FROM libraries WHERE enabled AND (cardinality($1::text[]) = 0 OR lower(name) = ANY($1)) ORDER BY position`, lowerAll(args))
		if err != nil {
			return err
		}
		type lib struct {
			id   int
			name string
		}
		var libs []lib
		for rows.Next() {
			var l lib
			if err := rows.Scan(&l.id, &l.name); err != nil {
				return err
			}
			libs = append(libs, l)
		}
		if len(libs) == 0 {
			return errors.New("no matching library")
		}
		for _, l := range libs {
			n, err := sc.Reparse(ctx, l.id)
			if err != nil {
				return fmt.Errorf("%s: %w", l.name, err)
			}
			fmt.Printf("%s: %d releases read again\n", l.name, n)
		}
		// genres (zipscript hints), release flags and counts from the index
		return sc.Recount(ctx)
	case "embed":
		return runEmbed(ctx, cfg, pool, args)
	case "serve":
		return serve(ctx, cfg, pool, store, sc)
	}
	return fmt.Errorf("unknown command %q", cmd)
}

func serve(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, store *auth.Store, sc *scanner.Scanner) error {
	if cfg.AuthMode == "users" {
		if err := store.Bootstrap(ctx, cfg.AdminUser, cfg.AdminPassword); err != nil {
			return err
		}
	}
	api.SetScanContext(ctx)
	apiSrv := api.New(cfg, pool, store, sc, web.Handler())
	apiSrv.StartCast(ctx)
	apiSrv.StartIndexer(ctx) // the ai analysis, when an admin switched it on
	apiSrv.StartAtlas(ctx)   // the sound map of the ai atlas, computed ahead
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	srv.RegisterOnShutdown(apiSrv.Close) // live chat streams would hold the shutdown up
	go schedule(ctx, cfg, sc, store)

	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.ListenAddr, "auth", cfg.AuthMode)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutCtx)
}

// schedule runs the start-up scan and the periodic quick/full scans.
func schedule(ctx context.Context, cfg *config.Config, sc *scanner.Scanner, store *auth.Store) {
	if cfg.ScanOnStart != "off" {
		if err := sc.Run(ctx, scanner.Mode(cfg.ScanOnStart)); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("start-up scan", "err", err)
		}
	}
	// the intervals are read every minute: the admin can change them while the server runs
	p := scanPlan{start: time.Now()}
	waiting := false
	check := time.NewTicker(time.Minute)
	defer check.Stop()
	purge := time.Tick(time.Hour)
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-check.C:
			if scan, full, err := sc.LastStarted(ctx); err != nil {
				slog.Warn("scan schedule", "err", err)
				continue
			} else {
				p.seen(scan, full)
			}
			mode := p.due(now, cfg.ScanIntervalQuick, cfg.ScanIntervalFull)
			if mode == "" {
				waiting = false
				continue
			}
			// the ai analysis or another scan is reading the shares: due until it is through
			if err := sc.Start(ctx, mode); errors.Is(err, scanner.ErrRunning) {
				if !waiting {
					slog.Info("scheduled scan waits", "mode", mode, "reason", err)
				}
				waiting = true
				continue
			} else if err != nil {
				slog.Error("scheduled scan", "err", err)
			}
			waiting = false
			p.started(mode, now)
		case <-purge:
			store.PurgeExpired(ctx)
		}
	}
}

// scanStartDelay: an overdue scan does not begin right after the server start.
const scanStartDelay = 10 * time.Minute

// scanPlan decides when the periodic scans are due. The intervals count from the last scan of all
// libraries, also one by hand or before a restart; without any, from the server start.
type scanPlan struct {
	start, scan, full time.Time
}

func (p *scanPlan) seen(scan, full time.Time) {
	if scan.After(p.scan) {
		p.scan = scan
	}
	if full.After(p.full) {
		p.full = full
	}
}

func (p *scanPlan) started(mode scanner.Mode, now time.Time) {
	p.scan = now
	if mode == scanner.Full {
		p.full = now
	}
}

// due returns the scan to start now, "" = none. A full scan counts as a quick one too.
func (p *scanPlan) due(now time.Time, quick, full time.Duration) scanner.Mode {
	over := func(last time.Time, d time.Duration) bool {
		if last.IsZero() {
			last = p.start
		}
		return d > 0 && now.Sub(last) >= d
	}
	switch {
	case now.Sub(p.start) < min(scanStartDelay, max(quick, full)):
		return ""
	case over(p.full, full):
		return scanner.Full
	case over(p.scan, quick):
		return scanner.Quick
	}
	return ""
}

// runEmbed: "embed test [N]" analyses N random tracks (default 200) and reports how long the
// whole collection would take; "embed [N]" works through the tracks without a vector.
func runEmbed(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, args []string) error {
	if cfg.EmbedURL == "" {
		return errors.New("set PAFS_EMBED_URL (the embedder service, e.g. http://127.0.0.1:8091)")
	}
	opt := embed.Options{PerSec: cfg.EmbedPerSec, Excerpt: cfg.EmbedExcerpt, IOTimeout: cfg.IOTimeout, MaxHung: cfg.MaxHung, Hours: cfg.EmbedHours}
	if len(args) > 0 && args[0] == "test" {
		opt.Sample, opt.Limit, opt.Hours = true, 200, ""
		args = args[1:]
	}
	if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil || n <= 0 {
			return errors.New("usage: pafs embed [test] [N]")
		}
		opt.Limit = n
	}
	slog.Info("embed started", "tracks", opt.Limit, "sample", opt.Sample, "perSec", opt.PerSec, "excerpt", opt.Excerpt)
	st, err := embed.NewIndexer(pool, embed.NewClient(cfg.EmbedURL), opt).Run(ctx)
	done, total, failed, cerr := embed.Coverage(context.Background(), pool)
	n := max(st.Done, 1)
	fmt.Printf("\nanalysed %d tracks, %d skipped, %.1f MB read in %s", st.Done, st.Failed, float64(st.Bytes)/(1<<20), st.Wall.Round(time.Second))
	if st.Stopped != "" {
		fmt.Printf(" (%s)", st.Stopped)
	}
	fmt.Printf("\nper track: share read %s, decode %s, model %s\n",
		(st.Read / time.Duration(n)).Round(time.Millisecond), (st.Decode / time.Duration(n)).Round(time.Millisecond),
		(st.Infer / time.Duration(n)).Round(time.Millisecond))
	if cerr == nil {
		left := total - done - failed
		pace := st.Wall / time.Duration(n) // whichever is slower: the model or the read brake
		fmt.Printf("collection: %d of %d tracks analysed, %d skipped, %d to go\n", done, total, failed, left)
		fmt.Printf("at this pace (%s per track) the rest takes %s and reads %.0f GB from the shares\n",
			pace.Round(time.Millisecond), (pace * time.Duration(left)).Round(time.Minute),
			float64(st.Bytes)/float64(n)*float64(left)/(1<<30))
	}
	return err
}

func lowerAll(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[i] = strings.ToLower(v)
	}
	return out
}

func healthcheck() int {
	addr := os.Getenv(config.Prefix + "LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return 1
	}
	return 0
}
