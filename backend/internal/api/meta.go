package api

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/giopera/transit-viewer/backend/internal/db"
	"github.com/giopera/transit-viewer/backend/internal/feeds"
	"github.com/giopera/transit-viewer/backend/internal/osmfeed"
	"github.com/giopera/transit-viewer/backend/internal/pipeline"
)

func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, r, 200, map[string]any{"name": "Transit API (OSM public transport relations checked, and compared with the operators' timetables)", "version": Version, "docs": "/docs",
		"endpoints": []string{"/v1/routes", "/v1/routes/{id}", "/v1/lines", "/v1/list", "/v1/feeds", "/v1/changes.atom", "/v1/stats", "/v1/status"}})
}

// listFeeds: every source, with its trust flags and how it agrees with OSM.
func (s *Server) listFeeds(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	type state struct {
		Checked  *time.Time      `json:"checked_at"`
		Loaded   *time.Time      `json:"loaded_at"`
		Stats    json.RawMessage `json:"stats,omitempty"`
		Problems json.RawMessage `json:"problems,omitempty"`
		Audit    json.RawMessage `json:"audit,omitempty"`
		Error    *string         `json:"error,omitempty"`
	}
	rows, err := s.pool.Query(ctx, "SELECT id, checked_at, loaded_at, stats, problems, audit, error FROM feed")
	if err != nil {
		fail(w, r, err)
		return
	}
	defer rows.Close()
	known := map[string]state{}
	for rows.Next() {
		var id string
		var x state
		if err := rows.Scan(&id, &x.Checked, &x.Loaded, &x.Stats, &x.Problems, &x.Audit, &x.Error); err != nil {
			fail(w, r, err)
			return
		}
		known[id] = x
	}
	if err := rows.Err(); err != nil {
		fail(w, r, err)
		return
	}
	type item struct {
		ID       string      `json:"id"`
		Name     string      `json:"name"`
		Area     string      `json:"area"`
		Source   string      `json:"source"`
		Page     string      `json:"page"`
		Disabled bool        `json:"disabled,omitempty"`
		Trust    feeds.Trust `json:"trust"`
		Note     string      `json:"note,omitempty"`
		state
	}
	items := make([]item, 0, len(s.feeds))
	for _, f := range s.feeds {
		items = append(items, item{f.ID, f.Name, f.Area, f.Source, f.Page(), f.Disabled, f.Trust, f.Note, known[f.ID]})
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, r, 200, map[string]any{"feeds": items})
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.begin(w, r, nil); !ok {
		return
	}
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	b, err := pipeline.Last(ctx, s.pool)
	if err != nil {
		fail(w, r, err)
		return
	}
	schemes := map[string]int{}
	rows, err := s.pool.Query(ctx, "SELECT scheme, count(*) FROM result WHERE scheme IS NOT NULL GROUP BY 1")
	if err != nil {
		fail(w, r, err)
		return
	}
	var scheme string
	var n int
	if _, err := pgx.ForEachRow(rows, []any{&scheme, &n}, func() error { schemes[scheme] = n; return nil }); err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, r, 200, map[string]any{"generation": b.Generation, "matches": b.Matches, "health": b.Health, "issues": b.Issues, "modes": b.Modes, "schemes": schemes})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	b, err := pipeline.Last(ctx, s.pool)
	if err != nil {
		fail(w, r, err)
		return
	}
	var o osmfeed.State
	if _, err := db.GetState(ctx, s.pool, "osm", &o); err != nil {
		fail(w, r, err)
		return
	}
	var heartbeat string
	if _, err := db.GetState(ctx, s.pool, "heartbeat", &heartbeat); err != nil {
		fail(w, r, err)
		return
	}
	enabled := 0
	for _, f := range s.feeds {
		if !f.Disabled {
			enabled++
		}
	}
	var loaded, failed int
	var last *time.Time
	if err := s.pool.QueryRow(ctx, "SELECT count(loaded_at), count(error), max(checked_at) FROM feed").Scan(&loaded, &failed, &last); err != nil {
		fail(w, r, err)
		return
	}
	jobs := map[string]json.RawMessage{}
	rows, err := s.pool.Query(ctx, "SELECT substr(key, 7), value FROM kv_state WHERE key LIKE 'error.%'")
	if err != nil {
		fail(w, r, err)
		return
	}
	var name string
	var value []byte
	if _, err := pgx.ForEachRow(rows, []any{&name, &value}, func() error {
		var e struct {
			At string `json:"at"` // the text of the error can name internal hosts
		}
		_ = json.Unmarshal(value, &e)
		jobs[name], _ = json.Marshal(e)
		return nil
	}); err != nil {
		fail(w, r, err)
		return
	}
	var build any
	if b.Generation > 0 {
		build = map[string]any{"generation": b.Generation, "built_at": b.BuiltAt.Format(time.RFC3339), "seconds": b.Seconds}
	}
	writeJSON(w, r, 200, map[string]any{"version": Version, "osm": o, "build": build, "worker_seen_at": heartbeat, "errors": jobs,
		"feeds": map[string]any{"total": enabled, "loaded": loaded, "failed": failed, "checked_at": last}})
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if _, err := s.pool.Exec(ctx, "SELECT 1"); err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, r, 200, map[string]bool{"ok": true})
}

// titles are the problems in Italian, for the Atom feed; the page has its own.
var titles = map[string]string{
	"empty": "Relazione vuota", "gap": "Percorso interrotto", "unsorted": "Way non in ordine", "unsplit": "Way da dividere", "no_ways": "Nessuna strada nel percorso",
	"no_stops": "Nessuna fermata", "stop_far": "Fermate lontane dal percorso", "stop_order": "Fermate in un ordine diverso dal percorso", "path_reversed": "Percorso al contrario",
	"oneway": "Senso unico al contrario", "access": "Strada vietata agli autobus", "wrong_way": "Way non adatta al mezzo", "closed_way": "Way in costruzione o dismessa",
	"not_a_stop": "Fermata senza tag", "closed_stop": "Fermata dismessa", "no_ref": "Manca il numero della linea", "bad_colour": "Colore non valido",
	"from_to_swapped": "Partenza e arrivo scambiati", "master_ref": "Numero diverso dalla linea (route_master)", "master_mode": "Mezzo diverso dalla linea (route_master)",
	"stops_missing": "Fermate mancanti rispetto all'orario", "stops_extra": "Fermate che l'orario non ha", "ref_differs": "Numero diverso dall'orario",
	"path_differs": "Percorso diverso da quello dell'operatore", "not_in_feed": "Linea assente dall'orario",
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr,omitempty"`
}

type atomEntry struct {
	ID      string   `xml:"id"`
	Title   string   `xml:"title"`
	Updated string   `xml:"updated"`
	Link    atomLink `xml:"link"`
	Summary string   `xml:"summary"`
}

type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	ID      string      `xml:"id"`
	Title   string      `xml:"title"`
	Updated string      `xml:"updated"`
	Author  string      `xml:"author>name"`
	Rights  string      `xml:"rights"`
	Links   []atomLink  `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

// changes: the problems that appeared since the site started, newest first. It
// takes the same filters as the lists, so one can follow an area or an operator.
func (s *Server) changes(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilter(r, false, "geom")
	limit, e1 := intParam(r, "limit", 100, 1, 500)
	if err := errors.Join(err, e1); err != nil {
		detail(w, r, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	rows, err := s.pool.Query(ctx, `SELECT f.osm_id, f.code, f.first_seen, COALESCE(result.mode, ''), COALESCE(ref, ''), COALESCE(name, ''), COALESCE(operator, ''), ST_X(geom), ST_Y(geom)
		FROM finding f JOIN result ON result.id = 'r' || f.osm_id
		WHERE f.resolved_at IS NULL AND NOT f.baseline AND `+f.where()+` ORDER BY f.first_seen DESC, f.osm_id LIMIT `+fmt.Sprint(limit), f.args...)
	if err != nil {
		fail(w, r, err)
		return
	}
	out := atomFeed{ID: s.cfg.SiteURL + "/", Title: "Trasporto pubblico su OpenStreetMap: nuovi problemi", Author: "transit-viewer", Updated: time.Now().UTC().Format(time.RFC3339),
		Rights: "Dati © contributori di OpenStreetMap (ODbL)", Links: []atomLink{{Href: s.cfg.SiteURL + "/"}}}
	var id int64
	var code, mode, ref, name, operator string
	var seen time.Time
	var lon, lat float64
	_, err = pgx.ForEachRow(rows, []any{&id, &code, &seen, &mode, &ref, &name, &operator, &lon, &lat}, func() error {
		at := seen.UTC().Format(time.RFC3339)
		if len(out.Entries) == 0 {
			out.Updated = at
		}
		title := cmp.Or(titles[code], code)
		out.Entries = append(out.Entries, atomEntry{ID: fmt.Sprintf("%s/?r=%d&code=%s&t=%d", s.cfg.SiteURL, id, code, seen.Unix()), Updated: at,
			Title:   fmt.Sprintf("%s: %s", title, cmp.Or(name, strings.TrimSpace(mode+" "+ref), fmt.Sprintf("relazione %d", id))),
			Link:    atomLink{Href: fmt.Sprintf("%s/?r=%d#14/%.5f/%.5f", s.cfg.SiteURL, id, lat, lon)},
			Summary: strings.TrimSpace(fmt.Sprintf("%s. https://www.openstreetmap.org/relation/%d", operator, id))})
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	b, err := xml.MarshalIndent(out, "", " ")
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=600")
	w.Write([]byte(xml.Header))
	w.Write(b)
}

const docsHTML = `<!DOCTYPE html>
<html><head><title>Transit API - Swagger UI</title>
<link type="text/css" rel="stylesheet" href="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui.css">
</head><body><div id="swagger-ui"></div>
<script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
<script>SwaggerUIBundle({url: "openapi.json", dom_id: "#swagger-ui", deepLinking: true});</script>
</body></html>`

func docs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(docsHTML))
}
