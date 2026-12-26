// Command transit runs the transit backend (OSM public transport relations
// checked and compared with the timetables): the HTTP API and the worker.
//
//	transit serve                HTTP API on LISTEN_ADDR (default :8000)
//	transit worker [--once]      job loop: nightly refresh of the feeds, comparison
//	transit build                run the comparison now
//	transit refresh FEED...      check these feeds now (all: every feed)
//	transit check RELATION...    print what is wrong with some OSM relations
//	transit audit [FEED...]      how the feeds agree with OSM, to set the trust flags
//	transit read FEED FILE       read a local copy of a feed and print a summary (add --save to use it)
//	transit healthcheck          exit 0 if the local API answers /healthz
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	_ "time/tzdata" // the image has no time zones

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/transit-viewer/backend/internal/api"
	"github.com/giopera/transit-viewer/backend/internal/compare"
	"github.com/giopera/transit-viewer/backend/internal/config"
	"github.com/giopera/transit-viewer/backend/internal/db"
	"github.com/giopera/transit-viewer/backend/internal/feeds"
	"github.com/giopera/transit-viewer/backend/internal/osmfeed"
	"github.com/giopera/transit-viewer/backend/internal/pipeline"
	"github.com/giopera/transit-viewer/backend/internal/refresh"
	"github.com/giopera/transit-viewer/backend/internal/worker"
)

const usage = `usage: transit serve | worker [--once] | build | refresh FEED...|all | check RELATION... | audit [FEED...] | read FEED FILE [--save] | healthcheck`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := run(ctx, os.Args[1], os.Args[2:]); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cmd string, args []string) error {
	cfg := config.Load()
	if cmd == "healthcheck" {
		return healthcheck(cfg)
	}
	list, err := feeds.Load(cfg.FeedsFile)
	if err != nil {
		return err
	}
	if cmd == "read" {
		return read(cfg, list, args)
	}
	if !slices.Contains([]string{"serve", "worker", "build", "refresh", "check", "audit"}, cmd) {
		return errors.New(usage)
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL, 8, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	if cmd == "serve" {
		return serve(ctx, cfg, pool, list)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return err
	}
	switch cmd {
	case "worker":
		worker.New(cfg, pool, list).Loop(ctx, slices.Contains(args, "--once"))
		return nil
	case "build":
		state, err := osmfeed.Read(ctx, pool, cfg)
		if err != nil {
			return err
		}
		b, err := pipeline.Run(ctx, cfg, pool, list, state.DataVersion)
		if err == nil {
			b.Announced = nil
			printJSON(b)
		}
		return err
	case "refresh":
		return refreshNow(ctx, cfg, pool, list, args)
	case "check":
		return printChecks(ctx, pool, args)
	default:
		return audit(ctx, pool, args)
	}
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func serve(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, list []*feeds.Feed) error {
	srv := &http.Server{Addr: cfg.ListenAddr, Handler: api.New(cfg, pool, list), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	slog.Info("API listening", "addr", cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func refreshNow(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, list []*feeds.Feed, ids []string) error {
	if len(ids) == 0 {
		return errors.New(usage)
	}
	r := refresh.New(cfg, pool, list)
	n := 0
	for _, f := range list {
		if f.Disabled || !slices.Contains(ids, f.ID) && ids[0] != "all" {
			continue
		}
		if n++; n > 1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(cfg.FeedPause):
			}
		}
		if err := r.Now(ctx, f); err != nil {
			return err
		}
	}
	if n == 0 {
		return errors.New("no such feed")
	}
	return nil
}

func printChecks(ctx context.Context, pool *pgxpool.Pool, ids []string) error {
	for _, id := range ids {
		var issues, det []byte
		var match, health string
		err := pool.QueryRow(ctx, "SELECT match, health, issues, detail->'line' FROM result WHERE id = $1", "r"+strings.TrimPrefix(id, "r")).Scan(&match, &health, &issues, &det)
		if err != nil {
			return fmt.Errorf("relation %s: %w", id, err)
		}
		if det == nil {
			det = []byte("null")
		}
		printJSON(map[string]any{"relation": id, "match": match, "health": health, "issues": json.RawMessage(issues), "line": json.RawMessage(det)})
	}
	return nil
}

func audit(ctx context.Context, pool *pgxpool.Pool, ids []string) error {
	rows, err := pool.Query(ctx, "SELECT id, COALESCE((stats->>'lines')::int, 0), audit FROM feed WHERE audit IS NOT NULL ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	t := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "feed\tlines\ton OSM\trelations\tstops\tmetres\tnames\tcodes\tnumbers\tcolours\toperators\tswitched off")
	pct := func(r compare.Rate) string {
		if r.Total == 0 {
			return "-"
		}
		return fmt.Sprintf("%d%%", 100*r.OK/r.Total)
	}
	for rows.Next() {
		var id string
		var lines int
		var a compare.Audit
		if err := rows.Scan(&id, &lines, &a); err != nil {
			return err
		}
		if len(ids) > 0 && !slices.Contains(ids, id) {
			continue
		}
		fmt.Fprintf(t, "%s\t%d\t%d\t%d\t%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", id, lines, a.Lines, a.Relations, pct(a.Stops), a.Distance, pct(a.Names), pct(a.Codes), pct(a.Refs),
			pct(a.Colours), pct(a.Operators), strings.Join(a.Off, " "))
	}
	t.Flush()
	return rows.Err()
}

func read(cfg *config.Config, list []*feeds.Feed, args []string) error {
	save := slices.Contains(args, "--save")
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--save" })
	if len(args) != 2 {
		return errors.New(usage)
	}
	i := slices.IndexFunc(list, func(f *feeds.Feed) bool { return f.ID == args[0] })
	if i < 0 {
		return fmt.Errorf("no feed %q", args[0])
	}
	d, err := feeds.ReadFile(args[1], list[i], time.Now().In(cfg.Location))
	if err != nil {
		return err
	}
	printJSON(map[string]any{"feed": args[0], "stats": d.Stats(), "problems": d.Problems, "first_lines": d.Lines[:min(5, len(d.Lines))], "first_stops": d.Stops[:min(5, len(d.Stops))]})
	if save {
		return d.Save(cfg.DataDir, args[0])
	}
	return nil
}

func healthcheck(cfg *config.Config) error {
	addr := cfg.ListenAddr
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("healthz: HTTP %d", resp.StatusCode)
	}
	return nil
}
