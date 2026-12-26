package osm

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/giopera/transit-viewer/backend/internal/db"
	"github.com/giopera/transit-viewer/backend/internal/geo"
)

// Load reads the feed kept by the OSM updater: the relations and stops of the
// view osm_feeds.<feed>, and the ways and nodes that the relations use.
func Load(ctx context.Context, q db.Querier, feed string) (*Data, error) {
	d := &Data{Ways: map[int64]*Way{}, Nodes: map[int64]*Node{}, Areas: map[int64]*Node{}}
	words := interner{}
	view := pgx.Identifier{"osm_feeds", feed}.Sanitize()

	rows, err := q.Query(ctx, `SELECT osm_type::text, osm_id, version, timestamp, tags, members, ST_X(point), ST_Y(point) FROM `+view+`
		WHERE osm_type <> 'w' AND point IS NOT NULL ORDER BY osm_type, osm_id`)
	if err != nil {
		return nil, err
	}
	var kind string
	var id int64
	var version int
	var at *time.Time
	var tags, members []byte
	var p geo.Point
	_, err = pgx.ForEachRow(rows, []any{&kind, &id, &version, &at, &tags, &members, &p.Lon, &p.Lat}, func() error {
		t, err := words.tags(tags, nil)
		if err != nil {
			return err
		}
		if kind == "n" {
			d.Nodes[id] = &Node{ID: id, Tags: t, Point: p}
			return nil
		}
		d.Areas[id] = &Node{ID: id, Tags: t, Point: p}
		if t["type"] != "route" && t["type"] != "route_master" {
			return nil
		}
		r := &Relation{ID: id, Version: version, Tags: t, Point: p}
		if at != nil {
			r.Time = *at
		}
		if members != nil {
			var raw [][3]any
			if err := json.Unmarshal(members, &raw); err != nil {
				return fmt.Errorf("members of relation %d: %w", id, err)
			}
			for _, m := range raw {
				k, _ := m[0].(string)
				n, _ := m[1].(float64) // exact: OSM ids are far below 2^53
				role, _ := m[2].(string)
				if k == "" {
					continue
				}
				r.Members = append(r.Members, Member{k[0], int64(n), role})
			}
		}
		if t["type"] == "route_master" {
			d.Masters = append(d.Masters, r)
		} else if Modes[t["route"]] {
			d.Routes = append(d.Routes, r)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	rows, err = q.Query(ctx, `SELECT osm_id, tags, ST_X(geom), ST_Y(geom) FROM osmu.member_node WHERE geom IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	_, err = pgx.ForEachRow(rows, []any{&id, &tags, &p.Lon, &p.Lat}, func() error {
		if d.Nodes[id] != nil {
			return nil
		}
		t, err := words.tags(tags, nil)
		d.Nodes[id] = &Node{ID: id, Tags: t, Point: p}
		return err
	})
	if err != nil {
		return nil, err
	}

	rows, err = q.Query(ctx, `SELECT osm_id, tags, nodes, ST_AsBinary(geom, 'NDR') FROM osmu.member_way`)
	if err != nil {
		return nil, err
	}
	var nodes []int64
	var wkb []byte
	_, err = pgx.ForEachRow(rows, []any{&id, &tags, &nodes, &wkb}, func() error {
		t, err := words.tags(tags, wayTag) // most tags of the roads are not needed
		if err != nil {
			return err
		}
		d.Ways[id] = &Way{ID: id, Tags: t, Nodes: append([]int64(nil), nodes...), Line: lineWKB(wkb)}
		return nil
	})
	if err != nil {
		return nil, err
	}
	d.link()
	return d, nil
}

// link connects the routes to their masters.
func (d *Data) link() {
	byID := map[int64]*Relation{}
	for _, r := range d.Routes {
		byID[r.ID] = r
	}
	for _, m := range d.Masters {
		for _, x := range m.Members {
			if r := byID[x.ID]; x.Type == 'r' && r != nil {
				r.Masters = append(r.Masters, m)
			}
		}
	}
}

// interner keeps one copy of the strings that repeat: there are half a million
// objects, nearly all with the same keys and values.
type interner map[string]string

func (in interner) one(s string) string {
	if x, ok := in[s]; ok {
		return x
	}
	in[s] = s
	return s
}

// tags decodes the tags of an object, only those that keep wants when given.
func (in interner) tags(b []byte, keep func(string) bool) (map[string]string, error) {
	var all map[string]string
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	n := len(all)
	if keep != nil {
		n = 0
		for k := range all {
			if keep(k) {
				n++
			}
		}
	}
	if n == 0 {
		return nil, nil // reading a nil map is fine
	}
	t := make(map[string]string, n)
	for k, v := range all {
		if keep == nil || keep(k) {
			t[in.one(k)] = in.one(v)
		}
	}
	return t, nil
}

func wayTag(k string) bool {
	switch k {
	case "highway", "railway", "route", "junction", "oneway", "access", "vehicle", "motor_vehicle", "bus", "psv", "tourist_bus", "public_transport",
		"name", "ref", "busway", "ferry", "service", "construction", "local_ref", "man_made", "embedded_rails":
		return true
	}
	for _, p := range []string{"oneway:", "busway:", "lanes:psv", "lanes:bus", "bus:", "psv:", "disused:", "abandoned:", "removed:", "razed:", "was:", "access:"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return strings.HasPrefix(k, "motor_vehicle:")
}

// lineWKB decodes a little-endian WKB line string.
func lineWKB(b []byte) []geo.Point {
	if len(b) < 9 || b[0] != 1 || binary.LittleEndian.Uint32(b[1:]) != 2 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b[5:]))
	if len(b) < 9+16*n {
		return nil
	}
	out := make([]geo.Point, n)
	for i := range out {
		o := 9 + 16*i
		out[i] = geo.Point{Lon: math.Float64frombits(binary.LittleEndian.Uint64(b[o:])), Lat: math.Float64frombits(binary.LittleEndian.Uint64(b[o+8:]))}
	}
	return out
}
