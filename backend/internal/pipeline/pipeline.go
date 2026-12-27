// Package pipeline runs the checks and the comparison and stores the outcome.
package pipeline

import (
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/transit-viewer/backend/internal/check"
	"github.com/giopera/transit-viewer/backend/internal/compare"
	"github.com/giopera/transit-viewer/backend/internal/config"
	"github.com/giopera/transit-viewer/backend/internal/db"
	"github.com/giopera/transit-viewer/backend/internal/feeds"
	"github.com/giopera/transit-viewer/backend/internal/geo"
	"github.com/giopera/transit-viewer/backend/internal/osm"
)

// ModelVersion must grow when the checks change: the results are computed
// again, and what the new checks find is not announced as new.
const ModelVersion = 3

// Build is the state of the last run.
type Build struct {
	Generation int            `json:"generation"`
	Model      int            `json:"model"`
	OSMVersion int64          `json:"osm_version"`
	FeedsAt    time.Time      `json:"feeds_at"` // newest feed used
	BuiltAt    time.Time      `json:"built_at"`
	Seconds    float64        `json:"seconds"`
	Matches    map[string]int `json:"matches"`
	Health     map[string]int `json:"health"`
	Issues     map[string]int `json:"issues"`
	Modes      map[string]int `json:"modes"`
	Announced  []string       `json:"announced"` // feeds whose differences are not new any more
}

// Last returns the state of the last run.
func Last(ctx context.Context, q db.Querier) (Build, error) {
	var b Build
	_, err := db.GetState(ctx, q, "build", &b)
	return b, err
}

// Sources reads the feeds loaded so far.
func Sources(cfg *config.Config, list []*feeds.Feed) []*compare.Source {
	var out []*compare.Source
	for _, f := range list {
		if f.Disabled {
			continue
		}
		d, err := feeds.Open(cfg.DataDir, f.ID)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("feed file unreadable, it will be downloaded again", "feed", f.ID, "err", err)
			}
			continue
		}
		out = append(out, compare.NewSource(f, d))
	}
	return out
}

// Run compares everything and stores what changed.
func Run(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, list []*feeds.Feed, osmVersion int64) (*Build, error) {
	start := time.Now()
	prev, err := Last(ctx, pool)
	if err != nil {
		return nil, err
	}
	b := &Build{Generation: prev.Generation + 1, Model: ModelVersion, OSMVersion: osmVersion, BuiltAt: start.UTC(),
		Matches: map[string]int{}, Health: map[string]int{}, Issues: map[string]int{}, Modes: map[string]int{}}
	if err := pool.QueryRow(ctx, "SELECT COALESCE(max(loaded_at), 'epoch') FROM feed").Scan(&b.FeedsAt); err != nil {
		return nil, err
	}
	data, err := osm.Load(ctx, pool, cfg.OSMFeedName)
	if err != nil {
		return nil, err
	}
	sources := Sources(cfg, list)
	res := compare.Run(compare.Input{OSM: data, Sources: sources})
	for _, r := range res.Rows {
		b.Matches[r.Match]++
		b.Modes[r.Mode]++
		if r.Relation != nil {
			b.Health[r.Health]++
		}
		for _, c := range codes(r) {
			b.Issues[c]++
		}
	}
	for _, s := range sources {
		b.Announced = append(b.Announced, s.Feed.ID)
	}
	b.Seconds = math.Round(time.Since(start).Seconds()*10) / 10
	changed := 0
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		if changed, err = store(ctx, tx, res.Rows); err != nil {
			return err
		}
		if err := findings(ctx, tx, res.Rows, prev); err != nil {
			return err
		}
		for id, a := range res.Audits {
			j, _ := json.Marshal(a)
			if _, err := tx.Exec(ctx, "UPDATE feed SET audit = $2 WHERE id = $1", id, j); err != nil {
				return err
			}
		}
		return db.SetState(ctx, tx, "build", b)
	})
	if err != nil {
		return nil, err
	}
	slog.Info("comparison built", "rows", len(res.Rows), "changed", changed, "feeds", len(sources), "in", time.Since(start).Round(100*time.Millisecond))
	return b, nil
}

func codes(r *compare.Row) []string {
	out := []string{}
	for _, i := range r.Issues {
		if !slices.Contains(out, i.Code) {
			out = append(out, i.Code)
		}
	}
	return out
}

// Detail is the part of a result that only the page of one relation needs.
type Detail struct {
	Tags    map[string]string `json:"tags,omitempty"`
	Masters []int64           `json:"masters,omitempty"`
	Length  int               `json:"length,omitempty"` // metres
	Stops   []compare.StopRow `json:"stops"`
	Line    *compare.LineInfo `json:"line,omitempty"`
}

var shownTags = []string{"name", "ref", "operator", "network", "from", "to", "via", "colour", "route", "roundtrip", "interval", "duration", "opening_hours",
	"public_transport:version", "gtfs:feed", "gtfs:route_id", "gtfs:release_date", "website", "fixme"}

func detail(r *compare.Row) Detail {
	d := Detail{Stops: r.Stops, Line: r.Line}
	if d.Stops == nil {
		d.Stops = []compare.StopRow{}
	}
	if r.Relation != nil {
		d.Tags = map[string]string{}
		for _, k := range shownTags {
			if v := r.Relation.Tags[k]; v != "" {
				d.Tags[k] = v
			}
		}
		for _, m := range r.Relation.Masters {
			d.Masters = append(d.Masters, m.ID)
		}
		d.Length = int(r.Report.Length)
	}
	return d
}

var columns = []string{"id", "mode", "match", "health", "ref", "name", "operator", "feed", "osm_id", "osm_version", "point", "line", "codes", "issues", "detail", "hash"}

// store writes the rows that differ from the stored ones.
func store(ctx context.Context, tx pgx.Tx, rows []*compare.Row) (int, error) {
	old := map[string]string{}
	q, err := tx.Query(ctx, "SELECT id, hash FROM result")
	if err != nil {
		return 0, err
	}
	var id, hash string
	if _, err := pgx.ForEachRow(q, []any{&id, &hash}, func() error { old[id] = hash; return nil }); err != nil {
		return 0, err
	}
	var values [][]any
	for _, r := range rows {
		issues := r.Issues
		if issues == nil {
			issues = []check.Issue{}
		}
		is, _ := json.Marshal(issues)
		det, _ := json.Marshal(detail(r))
		var osmID, version any
		if r.Relation != nil {
			osmID, version = r.Relation.ID, r.Relation.Version
		}
		point, line := pointWKB(r.Point), linesWKB(r.Lines)
		h := sha1.New()
		json.NewEncoder(h).Encode([]any{r.Mode, r.Match, r.Health, r.Ref, r.Name, r.Operator, r.Feed, version})
		for _, b := range [][]byte{is, det, point, line} {
			h.Write(b)
		}
		sum := hex.EncodeToString(h.Sum(nil))
		if o, ok := old[r.ID]; ok {
			delete(old, r.ID)
			if o == sum {
				continue
			}
		}
		values = append(values, []any{r.ID, r.Mode, r.Match, r.Health, null(r.Ref), null(r.Name), null(r.Operator), null(r.Feed), osmID, version, point, line, codes(r), is, det, sum})
	}
	gone := make([]string, 0, len(old))
	for id := range old {
		gone = append(gone, id)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM result WHERE id = ANY($1)", gone); err != nil {
		return 0, err
	}
	if len(values) == 0 {
		return len(gone), nil
	}
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE result_new (id text, mode text, match text, health text, ref text, name text, operator text, feed text,
		osm_id bigint, osm_version integer, point bytea, line bytea, codes text[], issues jsonb, detail jsonb, hash text) ON COMMIT DROP`); err != nil {
		return 0, err
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"result_new"}, columns, pgx.CopyFromRows(values)); err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO result (id, mode, match, health, ref, name, operator, feed, osm_id, osm_version, geom, line, codes, issues, detail, hash)
		SELECT id, mode, match, health, ref, name, operator, feed, osm_id, osm_version, ST_GeomFromWKB(point, 4326), ST_GeomFromWKB(line, 4326), codes, issues, detail, hash FROM result_new
		ON CONFLICT (id) DO UPDATE SET mode = EXCLUDED.mode, match = EXCLUDED.match, health = EXCLUDED.health, ref = EXCLUDED.ref, name = EXCLUDED.name,
			operator = EXCLUDED.operator, feed = EXCLUDED.feed, osm_id = EXCLUDED.osm_id, osm_version = EXCLUDED.osm_version, geom = EXCLUDED.geom, line = EXCLUDED.line,
			codes = EXCLUDED.codes, issues = EXCLUDED.issues, detail = EXCLUDED.detail, hash = EXCLUDED.hash, updated_at = now()`)
	return len(values) + len(gone), err
}

func null(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// comparison are the codes that come from the feeds, not from OSM alone.
var comparison = map[string]bool{"stops_missing": true, "stops_extra": true, "ref_differs": true, "path_differs": true, "not_in_feed": true}

// findings keeps the history of the problems. What is there at the first run,
// or because a check or a feed is new, is a baseline: it is not news.
func findings(ctx context.Context, tx pgx.Tx, rows []*compare.Row, prev Build) error {
	var ids []int64
	var cs, levels []string
	var base []bool
	for _, r := range rows {
		if r.Relation == nil {
			continue
		}
		seen := map[string]bool{}
		for _, i := range r.Issues {
			if i.Level == check.Info || seen[i.Code] {
				continue
			}
			seen[i.Code] = true
			ids = append(ids, r.Relation.ID)
			cs = append(cs, i.Code)
			levels = append(levels, i.Level)
			base = append(base, prev.Model != ModelVersion || comparison[i.Code] && !slices.Contains(prev.Announced, r.Feed))
		}
	}
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE finding_new ON COMMIT DROP AS
		SELECT * FROM unnest($1::bigint[], $2::text[], $3::text[], $4::boolean[]) AS t(osm_id, code, level, baseline)`, ids, cs, levels, base); err != nil {
		return err
	}
	// A problem that comes back after it was solved is news again.
	if _, err := tx.Exec(ctx, `INSERT INTO finding (osm_id, code, level, baseline) SELECT osm_id, code, level, baseline FROM finding_new
		ON CONFLICT (osm_id, code) DO UPDATE SET level = EXCLUDED.level, resolved_at = NULL, first_seen = now(), baseline = EXCLUDED.baseline
		WHERE finding.resolved_at IS NOT NULL OR finding.level <> EXCLUDED.level AND EXCLUDED.level = 'error'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE finding f SET resolved_at = now() WHERE resolved_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM finding_new n WHERE n.osm_id = f.osm_id AND n.code = f.code)`); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "DELETE FROM finding WHERE resolved_at < now() - interval '180 days'")
	return err
}

func pointWKB(p geo.Point) []byte {
	b := []byte{1, 1, 0, 0, 0}
	b = binary.LittleEndian.AppendUint64(b, math.Float64bits(p.Lon))
	return binary.LittleEndian.AppendUint64(b, math.Float64bits(p.Lat))
}

// linesWKB is a multi line string, simplified and rounded for the map; nil without lines.
func linesWKB(lines [][]geo.Point) []byte {
	var body []byte
	n := uint32(0)
	for _, l := range lines {
		l = geo.Simplify(l, 5)
		if len(l) < 2 {
			continue
		}
		n++
		body = append(body, 1, 2, 0, 0, 0)
		body = binary.LittleEndian.AppendUint32(body, uint32(len(l)))
		for _, p := range l {
			body = binary.LittleEndian.AppendUint64(body, math.Float64bits(geo.Round(p.Lon)))
			body = binary.LittleEndian.AppendUint64(body, math.Float64bits(geo.Round(p.Lat)))
		}
	}
	if n == 0 {
		return nil
	}
	return append(binary.LittleEndian.AppendUint32([]byte{1, 5, 0, 0, 0}, n), body...)
}
