// Package refresh keeps the timetable feeds up to date: a few every night,
// starting from those that were checked least recently, because the timetables
// change some times a year and the sources are run by volunteers and by the
// State. A feed that did not change is not downloaded.
package refresh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/transit-viewer/backend/internal/config"
	"github.com/giopera/transit-viewer/backend/internal/db"
	"github.com/giopera/transit-viewer/backend/internal/feeds"
	"github.com/giopera/transit-viewer/backend/internal/netx"
)

const maxDownload = 500 << 20

// Refresher decides what to download, and does it.
type Refresher struct {
	cfg   *config.Config
	pool  *pgxpool.Pool
	feeds []*feeds.Feed
	last  time.Time // of the last request to a source

	catalogue   map[int64]string // versions of the CCISS resources
	catalogueAt time.Time
}

func New(cfg *config.Config, pool *pgxpool.Pool, list []*feeds.Feed) *Refresher {
	return &Refresher{cfg: cfg, pool: pool, feeds: list}
}

// Row is what is known about a feed.
type Row struct {
	Checked, Loaded *time.Time
	Version, Reader string
	Failures        int
	Lines           int
}

func (r *Refresher) rows(ctx context.Context) (map[string]Row, error) {
	out := map[string]Row{}
	rows, err := r.pool.Query(ctx, `SELECT id, checked_at, loaded_at, COALESCE(version, ''), COALESCE(reader, ''), failures, COALESCE((stats->>'lines')::int, 0) FROM feed`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var x Row
		if err := rows.Scan(&id, &x.Checked, &x.Loaded, &x.Version, &x.Reader, &x.Failures, &x.Lines); err != nil {
			return nil, err
		}
		out[id] = x
	}
	return out, rows.Err()
}

// night is the state of the nightly refresh, kept in the database so that a
// restart continues where it was.
type night struct {
	Date  string   `json:"date"` // local date of the last refresh started
	Queue []string `json:"queue"`
}

// Step refreshes at most one feed. It reports whether new data was stored.
func (r *Refresher) Step(ctx context.Context) (changed bool, err error) {
	if time.Since(r.last) < r.cfg.FeedPause {
		return false, nil
	}
	rows, err := r.rows(ctx)
	if err != nil {
		return false, err
	}
	var n night
	if _, err := db.GetState(ctx, r.pool, "refresh", &n); err != nil {
		return false, err
	}
	now := time.Now().In(r.cfg.Location)
	if today := now.Format(time.DateOnly); now.Hour() >= r.cfg.RefreshHour && n.Date != today {
		n = night{Date: today, Queue: Tonight(r.feeds, rows, r.cfg.FeedsPerNight)}
		slog.Info("nightly refresh", "feeds", n.Queue)
		if err := db.SetState(ctx, r.pool, "refresh", n); err != nil {
			return false, err
		}
	}
	var next *feeds.Feed
	fromQueue := false
	if len(n.Queue) > 0 {
		for _, f := range r.feeds {
			if f.ID == n.Queue[0] {
				next = f
			}
		}
		fromQueue = true
	} else if r.cfg.Bootstrap {
		for _, f := range r.feeds {
			if x := rows[f.ID]; !f.Disabled && x.Failures == 0 && (x.Loaded == nil || x.Reader != f.Reader()) {
				next = f
				break
			}
		}
	}
	if next != nil {
		changed, err = r.Update(ctx, next, rows[next.ID])
	}
	if fromQueue && ctx.Err() == nil {
		// Also after a failure: the feed waits for its next turn.
		n.Queue = n.Queue[1:]
		if e := db.SetState(ctx, r.pool, "refresh", n); err == nil {
			err = e
		}
	}
	return changed, err
}

// Tonight lists the feeds to check: those never loaded or that failed first,
// then the ones checked least recently.
func Tonight(list []*feeds.Feed, rows map[string]Row, n int) []string {
	type item struct {
		id string
		at time.Time
	}
	var items []item
	for _, f := range list {
		if f.Disabled {
			continue
		}
		x := rows[f.ID]
		it := item{id: f.ID}
		if x.Checked != nil && x.Loaded != nil {
			it.at = *x.Checked
		} else if x.Checked != nil { // never loaded and failing: must not take a place every night
			it.at = x.Checked.AddDate(0, 0, -3)
		}
		items = append(items, it)
	}
	var out []string
	for len(out) < n && len(items) > 0 {
		best := 0
		for i := range items {
			if items[i].at.Before(items[best].at) {
				best = i
			}
		}
		out = append(out, items[best].id)
		items = append(items[:best], items[best+1:]...)
	}
	return out
}

var errUnchanged = errors.New("unchanged")

// Update downloads and reads one feed, if it changed at the source.
func (r *Refresher) Update(ctx context.Context, f *feeds.Feed, old Row) (bool, error) {
	defer func() { r.last = time.Now() }()
	version := old.Version
	if old.Loaded == nil || old.Reader != f.Reader() {
		version = ""
	}
	start := time.Now()
	data, version, err := r.fetch(ctx, f, version)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil && len(data.Lines) == 0 {
		err = errors.New("no lines in the feed")
	}
	// A feed that suddenly lost most of its lines is more often a broken export
	// than a real cut: believe it only the second time.
	if err == nil && old.Failures == 0 && len(data.Lines)*10 < old.Lines*3 {
		err = fmt.Errorf("only %d lines, they were %d: kept the previous data until the next check", len(data.Lines), old.Lines)
	}
	switch {
	case errors.Is(err, errUnchanged):
		slog.Info("feed unchanged", "feed", f.ID)
		_, err = r.pool.Exec(ctx, `UPDATE feed SET checked_at = now(), error = NULL, failures = 0 WHERE id = $1`, f.ID)
		return false, err
	case err != nil:
		slog.Warn("feed not updated", "feed", f.ID, "err", err)
		_, e := r.pool.Exec(ctx, `INSERT INTO feed (id, checked_at, error, failures) VALUES ($1, now(), $2, 1)
			ON CONFLICT (id) DO UPDATE SET checked_at = now(), error = EXCLUDED.error, failures = feed.failures + 1`, f.ID, err.Error())
		return false, e
	}
	if err := data.Save(r.cfg.DataDir, f.ID); err != nil {
		return false, err
	}
	stats, _ := json.Marshal(data.Stats())
	problems, _ := json.Marshal(data.Problems)
	slog.Info("feed loaded", "feed", f.ID, "lines", len(data.Lines), "stops", len(data.Stops), "in", time.Since(start).Round(time.Second))
	_, err = r.pool.Exec(ctx, `INSERT INTO feed (id, checked_at, loaded_at, version, reader, stats, problems) VALUES ($1, now(), now(), $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET checked_at = now(), loaded_at = now(), version = EXCLUDED.version, reader = EXCLUDED.reader,
			stats = EXCLUDED.stats, problems = EXCLUDED.problems, error = NULL, failures = 0`, f.ID, version, f.Reader(), stats, problems)
	return err == nil, err
}

func (r *Refresher) fetch(ctx context.Context, f *feeds.Feed, version string) (*feeds.Data, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", f.Download(), nil)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if f.Source == "nap" && f.URL == "" {
		// The CCISS server gives no ETag; its catalogue has the date of each resource.
		cat, err := r.nap(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("CCISS catalogue: %w", err)
		}
		var ok bool
		if next, ok = cat[f.Asset]; !ok {
			return nil, "", fmt.Errorf("resource %d is no longer in the CCISS catalogue", f.Asset)
		}
		if version != "" && next == version {
			return nil, "", errUnchanged
		}
	} else {
		if f.Source == "busone" {
			req.Header.Set("X-BusOne-Client", r.cfg.BusOneClient)
			req.Header.Set("X-BusOne-Use", r.cfg.BusOneUse)
		}
		if version != "" {
			if strings.Contains(version, `"`) {
				req.Header.Set("If-None-Match", version)
			} else {
				req.Header.Set("If-Modified-Since", version)
			}
		}
	}
	resp, err := netx.Client(r.cfg.UserAgent, 30*time.Minute).Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil, "", errUnchanged
	}
	if err := netx.Check(resp); err != nil {
		return nil, "", err
	}
	if next == "" {
		if next = resp.Header.Get("ETag"); next == "" {
			next = resp.Header.Get("Last-Modified")
		}
	}
	tmp, err := os.CreateTemp(r.cfg.DataDir, "feed-*.tmp")
	if err != nil {
		return nil, "", err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, maxDownload+1))
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return nil, "", err
	}
	if n > maxDownload {
		return nil, "", fmt.Errorf("larger than %d MB", maxDownload>>20)
	}
	d, err := feeds.ReadFile(tmp.Name(), f, time.Now().In(r.cfg.Location))
	return d, next, err
}

var nextData = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__" type="application/json"[^>]*>(.*?)</script>`)

// nap returns the date of the last change of each resource of the CCISS
// National Access Point.
func (r *Refresher) nap(ctx context.Context) (map[int64]string, error) {
	if r.catalogue != nil && time.Since(r.catalogueAt) < 6*time.Hour {
		return r.catalogue, nil
	}
	out := map[int64]string{}
	for offset := 0; offset < 10000; offset += 500 {
		req, err := http.NewRequestWithContext(ctx, "GET", "https://www.cciss.it/nap/mmtis/public/en/catalog/Asset?maxRows=500&offset="+strconv.Itoa(offset), nil)
		if err != nil {
			return nil, err
		}
		resp, err := netx.Client(r.cfg.UserAgent, 2*time.Minute).Do(req)
		if err != nil {
			return nil, err
		}
		if err := netx.Check(resp); err != nil {
			return nil, err
		}
		page, err := io.ReadAll(io.LimitReader(resp.Body, 50<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		n, err := ParseCatalogue(page, out)
		if err != nil {
			return nil, err
		}
		if n < 500 {
			break
		}
	}
	r.catalogue, r.catalogueAt = out, time.Now()
	return out, nil
}

// ParseCatalogue adds the resources of one page of the catalogue to out, and returns how many there are.
func ParseCatalogue(page []byte, out map[int64]string) (int, error) {
	m := nextData.FindSubmatch(page)
	if m == nil {
		return 0, errors.New("the page of the catalogue changed: no data in it")
	}
	var doc struct {
		Props struct {
			PageProps struct {
				SearchResults []struct {
					ObjectID json.Number     `json:"objectId"`
					Modified json.RawMessage `json:"lastModificationDate"`
				} `json:"searchResults"`
			} `json:"pageProps"`
		} `json:"props"`
	}
	if err := json.Unmarshal(m[1], &doc); err != nil {
		return 0, err
	}
	list := doc.Props.PageProps.SearchResults
	for _, x := range list {
		id, err := x.ObjectID.Int64()
		if err != nil {
			return 0, err
		}
		out[id] = strings.Trim(string(x.Modified), `"`)
	}
	return len(list), nil
}

// Clean removes what is left of feeds that are no longer in the list.
func (r *Refresher) Clean(ctx context.Context) error {
	var ids []string
	keep := map[string]bool{}
	for _, f := range r.feeds {
		if !f.Disabled {
			ids = append(ids, f.ID)
			keep[f.ID+".gob.gz"] = true
		}
	}
	if _, err := r.pool.Exec(ctx, "DELETE FROM feed WHERE NOT id = ANY($1)", ids); err != nil {
		return err
	}
	files, _ := filepath.Glob(filepath.Join(r.cfg.DataDir, "feeds", "*.gob.gz"))
	for _, p := range files {
		if !keep[filepath.Base(p)] {
			os.Remove(p)
		}
	}
	old, _ := filepath.Glob(filepath.Join(r.cfg.DataDir, "feed-*.tmp")) // of a run that was killed
	for _, p := range old {
		os.Remove(p)
	}
	return nil
}

// Now checks one feed out of turn.
func (r *Refresher) Now(ctx context.Context, f *feeds.Feed) error {
	rows, err := r.rows(ctx)
	if err != nil {
		return err
	}
	_, err = r.Update(ctx, f, rows[f.ID])
	return err
}
