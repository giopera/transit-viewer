package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// masterRoute is a relation of a route_master, with its path.
type masterRoute struct {
	summary
	Relation int64           `json:"relation"`
	Known    bool            `json:"known"` // false: not in the data, for example outside Italy
	From     string          `json:"from,omitempty"`
	To       string          `json:"to,omitempty"`
	Length   int             `json:"length,omitempty"`
	Geometry json.RawMessage `json:"geometry,omitempty"`
}

// routeMembers are the relations that a route_master lists, in order and once
// each. The members come from the updater as [["r", 123, "role"], ...].
func routeMembers(members []byte) ([]int64, error) {
	ids := []int64{}
	if len(members) == 0 {
		return ids, nil
	}
	var raw [][]json.RawMessage
	if err := json.Unmarshal(members, &raw); err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	for _, m := range raw {
		if len(m) < 2 || string(m[0]) != `"r"` {
			continue
		}
		var id int64
		if err := json.Unmarshal(m[1], &id); err != nil {
			return nil, err
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// master: a route_master with all its relations.
func (s *Server) master(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		err = errors.New("the id must be the number of a route_master")
	}
	gen, ok := s.begin(w, r, err)
	if !ok {
		return
	}
	ctx, cancel := ctxTimeout(r)
	defer cancel()
	var version int
	var tags, members []byte
	err = s.pool.QueryRow(ctx, `SELECT version, tags, members FROM `+pgx.Identifier{"osm_feeds", s.cfg.OSMFeedName}.Sanitize()+`
		WHERE osm_type = 'r' AND osm_id = $1 AND tags->>'type' = 'route_master'`, id).Scan(&version, &tags, &members)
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
	ids, err := routeMembers(members)
	if err != nil {
		fail(w, r, err)
		return
	}
	rows, err := s.pool.Query(ctx, `SELECT `+summaryColumns+`, COALESCE(detail->'tags'->>'from', ''), COALESCE(detail->'tags'->>'to', ''),
		COALESCE((detail->>'length')::int, 0), ST_AsGeoJSON(line, 5) FROM result WHERE osm_id = ANY($1)`, ids)
	if err != nil {
		fail(w, r, err)
		return
	}
	known := map[int64]masterRoute{}
	var x masterRoute
	var g *string
	_, err = pgx.ForEachRow(rows, append(x.fields(), &x.From, &x.To, &x.Length, &g), func() error {
		p := x
		p.Known, p.Relation = true, *x.OSM
		if g != nil {
			p.Geometry = json.RawMessage(*g)
		}
		known[p.Relation] = p
		x = masterRoute{}
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	routes := make([]masterRoute, 0, len(ids))
	for _, i := range ids {
		p := known[i]
		p.Relation = i
		routes = append(routes, p)
	}
	writeJSON(w, r, 200, map[string]any{"generation": gen, "id": id, "version": version, "tags": json.RawMessage(tags),
		"url": fmt.Sprintf("https://www.openstreetmap.org/relation/%d", id), "routes": routes})
}
