// Package worker is the long-running job loop: the nightly refresh of the
// feeds and the comparison. OpenStreetMap data is kept up to date by the
// separate OSM updater.
//
// There is no cron: what was done last is in the database, so after a reboot
// the loop sees what is overdue and catches up. Every job can be killed at any
// moment and runs again.
package worker

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/transit-viewer/backend/internal/config"
	"github.com/giopera/transit-viewer/backend/internal/db"
	"github.com/giopera/transit-viewer/backend/internal/feeds"
	"github.com/giopera/transit-viewer/backend/internal/osmfeed"
	"github.com/giopera/transit-viewer/backend/internal/pipeline"
	"github.com/giopera/transit-viewer/backend/internal/refresh"
)

// Worker runs the job loop.
type Worker struct {
	cfg        *config.Config
	pool       *pgxpool.Pool
	feeds      []*feeds.Feed
	refresher  *refresh.Refresher
	registered time.Time
	until      map[string]time.Time // jobs that failed wait
	delay      map[string]time.Duration
}

func New(cfg *config.Config, pool *pgxpool.Pool, list []*feeds.Feed) *Worker {
	return &Worker{cfg: cfg, pool: pool, feeds: list, refresher: refresh.New(cfg, pool, list),
		until: map[string]time.Time{}, delay: map[string]time.Duration{}}
}

// run runs a job unless it failed recently: 60 s, 120 s, ... up to an hour. The
// error is in kv_state, for /v1/status.
func (w *Worker) run(ctx context.Context, name string, fn func() error) bool {
	if time.Now().Before(w.until[name]) || ctx.Err() != nil {
		return false
	}
	err := fn()
	if ctx.Err() != nil {
		return false
	}
	if err == nil {
		delete(w.until, name)
		delete(w.delay, name)
		if err := db.DeleteState(ctx, w.pool, "error."+name); err != nil {
			slog.Warn("clearing job error", "job", name, "err", err)
		}
		return true
	}
	d := min(max(w.delay[name]*2, time.Minute), time.Hour)
	w.delay[name], w.until[name] = d, time.Now().Add(d)
	slog.Error("job failed", "job", name, "err", err, "retry_in", d)
	// The database itself may be the problem: ignore a failure here.
	_ = db.SetState(ctx, w.pool, "error."+name, map[string]any{"error": err.Error(), "at": time.Now().UTC().Format(time.RFC3339)})
	return false
}

// Step runs whatever is due.
func (w *Worker) Step(ctx context.Context) error {
	if time.Since(w.registered) > w.cfg.RegisterInterval {
		if w.run(ctx, "osm_feed", func() error { return osmfeed.Register(ctx, w.cfg) }) {
			w.registered = time.Now()
		}
	}
	w.run(ctx, "feeds", func() error { _, err := w.refresher.Step(ctx); return err })

	var state osmfeed.State
	if !w.run(ctx, "osm_sync", func() (err error) {
		if state, err = osmfeed.Read(ctx, w.pool, w.cfg); err == nil {
			err = db.SetState(ctx, w.pool, "osm", state)
		}
		return err
	}) {
		return nil
	}
	if state.Status == "ready" {
		due, err := w.due(ctx, state.DataVersion)
		if err != nil {
			return err
		}
		if due {
			w.run(ctx, "build", func() error {
				_, err := pipeline.Run(ctx, w.cfg, w.pool, w.feeds, state.DataVersion)
				debug.FreeOSMemory() // over 1 GB, not needed until the next run
				return err
			})
		}
	}
	return db.SetState(ctx, w.pool, "heartbeat", time.Now().UTC().Format(time.RFC3339))
}

// due reports whether the comparison must run again.
func (w *Worker) due(ctx context.Context, osmVersion int64) (bool, error) {
	b, err := pipeline.Last(ctx, w.pool)
	if err != nil || b.Model != pipeline.ModelVersion {
		return err == nil, err
	}
	if time.Since(b.BuiltAt) < w.cfg.BuildMinInterval {
		return false, nil
	}
	var newest time.Time
	if err := w.pool.QueryRow(ctx, "SELECT COALESCE(max(loaded_at), 'epoch') FROM feed").Scan(&newest); err != nil {
		return false, err
	}
	return b.OSMVersion != osmVersion || newest.After(b.FeedsAt), nil
}

// Loop runs Step every 15 seconds until ctx is cancelled.
func (w *Worker) Loop(ctx context.Context, once bool) {
	slog.Info("worker started", "feeds", len(w.feeds))
	w.run(ctx, "clean", func() error { return w.refresher.Clean(ctx) })
	for ctx.Err() == nil {
		if err := w.Step(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("worker step failed (database?), retrying", "err", err)
		}
		if once {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(15 * time.Second):
		}
	}
	slog.Info("worker stopped")
}
