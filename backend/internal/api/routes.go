package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/giopera/transit-viewer/backend/internal/osm"
)

var (
	matches  = []string{"same", "differs", "osm_only", "feed_only", "no_data"}
	healths  = []string{"ok", "info", "warning", "error", "none"}
	schemes  = []string{"v1", "v2", "unset"}
	codeRE   = regexp.MustCompile(`^[a-z_]{2,40}$`)
	errBBox  = errors.New("bbox must be minLon,minLat,maxLon,maxLat")
	allModes = func() (l []string) {
		for m := range osm.Modes {
			l = append(l, m)
		}
		slices.Sort(l)
		return
	}()
)

// filter is the part of a query that all the lists share.
type filter struct {
	bbox *[4]float64
	sql  []string
	args []any
}

func (f *filter) arg(v any) string {
	f.args = append(f.args, v)
	return "$" + strconv.Itoa(len(f.args))
}

func (f *filter) where() string {
	if len(f.sql) == 0 {
		return "true"
	}
	return strings.Join(f.sql, " AND ")
}

// parseFilter reads bbox, match, health, modes, scheme, issue, feed, operator and q.
// geometry is the column that must be in the bbox.
func parseFilter(r *http.Request, needBBox bool, geometry string) (*filter, error) {
	q := r.URL.Query()
	f := &filter{}
	if v := q.Get("bbox"); v != "" {
		parts := strings.Split(v, ",")
		if len(parts) != 4 {
			return nil, errBBox
		}
		var a [4]float64
		for i, x := range parts {
			n, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			if err != nil {
				return nil, errBBox
			}
			a[i] = n
		}
		if !(-180 <= a[0] && a[0] < a[2] && a[2] <= 180 && -90 <= a[1] && a[1] < a[3] && a[3] <= 90) {
			return nil, errBBox
		}
		f.bbox = &a
		f.sql = append(f.sql, fmt.Sprintf("%s && ST_MakeEnvelope(%s::float8, %s::float8, %s::float8, %s::float8, 4326)", geometry, f.arg(a[0]), f.arg(a[1]), f.arg(a[2]), f.arg(a[3])))
	} else if needBBox {
		return nil, errors.New("query parameter bbox is required")
	}
	for _, x := range []struct {
		name, column string
		known        []string
	}{{"match", "match", matches}, {"health", "health", healths}, {"modes", "mode", allModes}, {"scheme", "scheme", schemes}} {
		if list := splitList(q.Get(x.name)); len(list) > 0 {
			for _, v := range list {
				if !slices.Contains(x.known, v) {
					return nil, fmt.Errorf("%s must be among %s", x.name, strings.Join(x.known, ", "))
				}
			}
			f.sql = append(f.sql, x.column+" = ANY("+f.arg(list)+"::text[])")
		}
	}
	if list := splitList(q.Get("issue")); len(list) > 0 {
		for _, v := range list {
			if !codeRE.MatchString(v) {
				return nil, errors.New("issue must be a list of codes, like gap,stops_missing")
			}
		}
		f.sql = append(f.sql, "codes && "+f.arg(list)+"::text[]")
	}
	if v := q.Get("feed"); v != "" {
		f.sql = append(f.sql, "feed = "+f.arg(v))
	}
	if v := q.Get("operator"); v != "" {
		f.sql = append(f.sql, "strpos(lower(operator), lower("+f.arg(v)+")) > 0")
	}
	if v := q.Get("ref"); v != "" {
		f.sql = append(f.sql, "lower(ref) = lower("+f.arg(v)+")")
	}
	return f, nil
}

// begin answers the errors of the parameters and the cached requests; it
// reports the generation of the data and whether the caller must go on.
func (s *Server) begin(w http.ResponseWriter, r *http.Request, err error) (int, bool) {
	if err != nil {
		detail(w, r, http.StatusBadRequest, err.Error())
		return 0, false
	}
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	gen, err := s.generation(ctx)
	if err != nil {
		fail(w, r, err)
		return 0, false
	}
	return gen, !cached(w, r, gen)
}

const summaryColumns = `id, mode, match, health, COALESCE(ref, ''), COALESCE(name, ''), COALESCE(operator, ''), COALESCE(feed, ''), osm_id, codes, COALESCE(scheme, '')`

type summary struct {
	ID       string   `json:"id"`
	Mode     string   `json:"mode"`
	Match    string   `json:"match"`
	Health   string   `json:"health"`
	Ref      string   `json:"ref"`
	Name     string   `json:"name"`
	Operator string   `json:"operator"`
	Feed     string   `json:"feed,omitempty"`
	OSM      *int64   `json:"osm_id,omitempty"`
	Codes    []string `json:"codes,omitempty"`
	Scheme   string   `json:"scheme,omitempty"` // v1, v2 or unset; empty without a relation
	Lines    bool     `json:"line,omitempty"`   // it has a path, see /v1/lines
}

func (x *summary) fields() []any {
	return []any{&x.ID, &x.Mode, &x.Match, &x.Health, &x.Ref, &x.Name, &x.Operator, &x.Feed, &x.OSM, &x.Codes, &x.Scheme}
}

// routes: points on the map, or how many there are in each cell of a grid when they are too many.
func (s *Server) routes(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilter(r, true, "geom")
	limit, e1 := intParam(r, "limit", 1500, 1, 20000)
	grid, e2 := intParam(r, "grid", 16, 1, 256)
	gen, ok := s.begin(w, r, errors.Join(err, e1, e2))
	if !ok {
		return
	}
	limit = min(limit, s.cfg.APIMaxFeatures)
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	rows, err := s.pool.Query(ctx, "SELECT "+summaryColumns+", ST_X(geom), ST_Y(geom), line IS NOT NULL FROM result WHERE "+f.where()+" LIMIT "+strconv.Itoa(limit+1), f.args...)
	if err != nil {
		fail(w, r, err)
		return
	}
	feats := []any{}
	var x summary
	var lon, lat float64
	_, err = pgx.ForEachRow(rows, append(x.fields(), &lon, &lat, &x.Lines), func() error {
		p := x
		feats = append(feats, feature(p.ID, map[string]any{"type": "Point", "coordinates": []float64{lon, lat}}, p))
		x = summary{}
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	if len(feats) <= limit {
		writeJSON(w, r, 200, map[string]any{"type": "FeatureCollection", "clustered": false, "generation": gen, "features": feats})
		return
	}
	// Cells are anchored at 0,0, so that adjacent tiles requested separately line up.
	cell := max(f.bbox[2]-f.bbox[0], f.bbox[3]-f.bbox[1]) / float64(grid)
	rows, err = s.pool.Query(ctx, `
		SELECT ST_X(c), ST_Y(c), n, counts FROM (
			SELECT ST_Centroid(ST_Collect(geom)) AS c, sum(k)::int AS n, jsonb_object_agg(combo, k) AS counts
			FROM (SELECT ST_SnapToGrid(geom, `+f.arg(cell)+`::float8) AS cellg, match || '|' || health || '|' || mode || '|' || COALESCE(scheme, '') AS combo, count(*) AS k, ST_Collect(geom) AS geom
				FROM result WHERE `+f.where()+` GROUP BY 1, 2) s
			GROUP BY cellg) t`, f.args...)
	if err != nil {
		fail(w, r, err)
		return
	}
	feats = []any{}
	var n int
	var counts []byte
	_, err = pgx.ForEachRow(rows, []any{&lon, &lat, &n, &counts}, func() error {
		feats = append(feats, feature(nil, map[string]any{"type": "Point", "coordinates": []float64{lon, lat}},
			map[string]any{"cluster": true, "count": n, "counts": json.RawMessage(slices.Clone(counts))}))
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, r, 200, map[string]any{"type": "FeatureCollection", "clustered": true, "generation": gen, "features": feats})
}

func feature(id, geometry, properties any) map[string]any {
	f := map[string]any{"type": "Feature", "geometry": geometry, "properties": properties}
	if id != nil {
		f["id"] = id
	}
	return f
}

// lines: the paths in a small area, cut at its borders.
func (s *Server) lines(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilter(r, true, "line")
	limit, e1 := intParam(r, "limit", 800, 1, 3000)
	if err == nil && (f.bbox[2]-f.bbox[0] > 1 || f.bbox[3]-f.bbox[1] > 1) {
		err = errors.New("the bbox must be smaller than one degree")
	}
	gen, ok := s.begin(w, r, errors.Join(err, e1))
	if !ok {
		return
	}
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	rows, err := s.pool.Query(ctx, `SELECT * FROM (SELECT `+summaryColumns+`,
			ST_AsGeoJSON(ST_Multi(ST_CollectionExtract(ST_ClipByBox2D(line, ST_MakeEnvelope($1::float8, $2::float8, $3::float8, $4::float8, 4326)), 2)), 5) AS g
		FROM result WHERE `+f.where()+`) t WHERE g NOT LIKE '%"coordinates":[]%' LIMIT `+strconv.Itoa(limit+1), f.args...)
	if err != nil {
		fail(w, r, err)
		return
	}
	feats := []any{}
	var x summary
	var g *string
	_, err = pgx.ForEachRow(rows, append(x.fields(), &g), func() error {
		if g != nil {
			p := x
			feats = append(feats, feature(p.ID, json.RawMessage(*g), p))
		}
		x = summary{}
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	truncated := len(feats) > limit
	if truncated {
		feats = feats[:limit]
	}
	writeJSON(w, r, 200, map[string]any{"type": "FeatureCollection", "generation": gen, "truncated": truncated, "features": feats})
}

// list: a work list, the most serious problems first.
func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilter(r, false, "geom")
	limit, e1 := intParam(r, "limit", 200, 1, 2000)
	offset, e2 := intParam(r, "offset", 0, 0, 1000000)
	gen, ok := s.begin(w, r, errors.Join(err, e1, e2))
	if !ok {
		return
	}
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	rows, err := s.pool.Query(ctx, "SELECT "+summaryColumns+", ST_X(geom), ST_Y(geom), issues, count(*) OVER () FROM result WHERE "+f.where()+
		` ORDER BY array_position(ARRAY['error', 'warning', 'info', 'ok', 'none'], health), cardinality(codes) DESC, id LIMIT `+strconv.Itoa(limit)+" OFFSET "+strconv.Itoa(offset), f.args...)
	if err != nil {
		fail(w, r, err)
		return
	}
	type item struct {
		summary
		Lon    float64         `json:"lon"`
		Lat    float64         `json:"lat"`
		Issues json.RawMessage `json:"issues"`
	}
	items := []item{}
	total := 0
	var x item
	var issues []byte
	_, err = pgx.ForEachRow(rows, append(x.fields(), &x.Lon, &x.Lat, &issues, &total), func() error {
		p := x
		p.Codes, p.Issues = nil, slices.Clone(issues)
		items = append(items, p)
		x = item{}
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, r, 200, map[string]any{"generation": gen, "total": total, "items": items})
}

// route: everything about one relation (r123) or one line that OSM lacks (f:feed:line).
func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	gen, ok := s.begin(w, r, nil)
	if !ok {
		return
	}
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	var x summary
	var lon, lat float64
	var issues, det []byte
	var line *string
	var version *int32
	err := s.pool.QueryRow(ctx, "SELECT "+summaryColumns+", ST_X(geom), ST_Y(geom), osm_version, issues, detail, ST_AsGeoJSON(line, 5) FROM result WHERE id = $1", r.PathValue("id")).
		Scan(append(x.fields(), &lon, &lat, &version, &issues, &det, &line)...)
	if errors.Is(err, pgx.ErrNoRows) {
		w.Header().Del("ETag")
		w.Header().Del("Cache-Control")
		detail(w, r, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	out := map[string]any{"id": x.ID, "mode": x.Mode, "match": x.Match, "health": x.Health, "ref": x.Ref, "name": x.Name, "operator": x.Operator, "scheme": x.Scheme,
		"point": []float64{lon, lat}, "issues": json.RawMessage(issues), "generation": gen}
	if x.OSM != nil {
		out["osm"] = map[string]any{"id": *x.OSM, "version": version, "url": fmt.Sprintf("https://www.openstreetmap.org/relation/%d", *x.OSM)}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(det, &fields); err != nil {
		fail(w, r, err)
		return
	}
	for k, v := range fields {
		out[k] = v
	}
	if line != nil {
		out["geometry"] = json.RawMessage(*line)
	}
	for _, f := range s.feeds {
		if f.ID == x.Feed {
			out["feed"] = map[string]any{"id": f.ID, "name": f.Name, "source": f.Source, "page": f.Page(), "note": f.Note, "trust": f.Trust}
		}
	}
	writeJSON(w, r, 200, out)
}
