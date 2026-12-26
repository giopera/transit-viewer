package check

import (
	"slices"
	"testing"

	"github.com/giopera/transit-viewer/backend/internal/geo"
	"github.com/giopera/transit-viewer/backend/internal/osm"
)

// A road along the parallel: node n is at 12.40 + n/1000 degrees (about 83 m apart).
func pt(n int64) geo.Point { return geo.Point{Lon: 12.4 + float64(n)/1000, Lat: 41.9} }

func way(id int64, tags map[string]string, nodes ...int64) *osm.Way {
	w := &osm.Way{ID: id, Tags: tags, Nodes: nodes}
	if tags == nil {
		w.Tags = map[string]string{"highway": "primary"}
	}
	for _, n := range nodes {
		w.Line = append(w.Line, pt(n))
	}
	return w
}

func data(ways ...*osm.Way) *osm.Data {
	d := &osm.Data{Ways: map[int64]*osm.Way{}, Nodes: map[int64]*osm.Node{}, Areas: map[int64]*osm.Node{}}
	for _, w := range ways {
		d.Ways[w.ID] = w
	}
	for _, s := range []struct {
		n    int64
		name string
	}{{0, "Piazza Roma"}, {5, "Via Milano"}, {10, "Stazione"}} {
		p := pt(s.n)
		p.Lat += 0.00005
		d.Nodes[100+s.n] = &osm.Node{ID: 100 + s.n, Point: p, Tags: map[string]string{"highway": "bus_stop", "name": s.name}}
	}
	return d
}

func route(members ...osm.Member) *osm.Relation {
	r := &osm.Relation{ID: 1, Members: members, Tags: map[string]string{"type": "route", "route": "bus", "ref": "7", "operator": "Azienda", "from": "Piazza Roma", "to": "Stazione"}}
	r.Masters = []*osm.Relation{{ID: 2, Tags: map[string]string{"type": "route_master", "route_master": "bus", "ref": "7"}}}
	return r
}

func w(id int64) osm.Member { return osm.Member{Type: 'w', ID: id} }
func s(id int64) osm.Member { return osm.Member{Type: 'n', ID: id, Role: "platform"} }

func found(rep *Report) (l []string) {
	for _, i := range rep.Issues {
		l = append(l, i.Code)
	}
	slices.Sort(l)
	return
}

func TestRoute(t *testing.T) {
	good := []osm.Member{s(100), s(105), s(110), w(1), w(2), w(3)}
	roads := func() []*osm.Way {
		return []*osm.Way{way(1, nil, 0, 1, 2, 3), way(2, nil, 6, 5, 4, 3), way(3, nil, 6, 7, 8, 9, 10)}
	}
	oneway := map[string]string{"highway": "primary", "oneway": "yes"}
	for _, x := range []struct {
		name  string
		ways  []*osm.Way
		route *osm.Relation
		edit  func(d *osm.Data, r *osm.Relation)
		want  []string
	}{
		{"correct", roads(), route(good...), nil, nil},
		{"empty", nil, route(), nil, []string{"empty"}},
		{"gap", []*osm.Way{way(1, nil, 0, 1, 2, 3), way(3, nil, 6, 7, 8, 9, 10)}, route(s(100), s(105), s(110), w(1), w(3)), nil, []string{"gap", "stop_far"}},
		{"unsorted", roads(), route(s(100), s(105), s(110), w(2), w(1), w(3)), nil, []string{"unsorted"}},
		{"against a one-way road", []*osm.Way{way(1, nil, 0, 1, 2, 3), way(2, oneway, 6, 5, 4, 3), way(3, nil, 6, 7, 8, 9, 10)}, route(good...), nil, []string{"oneway"}},
		{"bus lane against a one-way road", []*osm.Way{way(1, nil, 0, 1, 2, 3), way(2, map[string]string{"highway": "primary", "oneway": "yes", "oneway:bus": "no"}, 6, 5, 4, 3), way(3, nil, 6, 7, 8, 9, 10)}, route(good...), nil, nil},
		{"footway", []*osm.Way{way(1, nil, 0, 1, 2, 3), way(2, map[string]string{"highway": "steps"}, 6, 5, 4, 3), way(3, nil, 6, 7, 8, 9, 10)}, route(good...), nil, []string{"wrong_way"}},
		{"stops in the wrong order", roads(), route(s(100), s(110), s(105), s(110), w(1), w(2), w(3)), func(d *osm.Data, r *osm.Relation) {
			d.Nodes[103] = &osm.Node{ID: 103, Point: pt(3), Tags: map[string]string{"highway": "bus_stop", "name": "Via Torino"}}
			r.Members = []osm.Member{s(100), s(105), s(103), s(110), w(1), w(2), w(3)}
		}, []string{"stop_order"}},
		{"not a stop", roads(), route(good...), func(d *osm.Data, r *osm.Relation) {
			d.Nodes[105].Tags = map[string]string{"amenity": "bench", "name": "Via Milano"}
		}, []string{"not_a_stop"}},
		{"stop no longer used", roads(), route(good...), func(d *osm.Data, r *osm.Relation) {
			d.Nodes[105].Tags = map[string]string{"disused:highway": "bus_stop", "name": "Via Milano"}
		}, []string{"closed_stop"}},
		{"tags", roads(), route(good...), func(d *osm.Data, r *osm.Relation) {
			r.Tags = map[string]string{"type": "route", "route": "bus", "colour": "rosso"}
			r.Masters = nil
		}, []string{"bad_colour", "no_from_to", "no_operator", "no_ref"}},
		{"from and to swapped", roads(), route(good...), func(d *osm.Data, r *osm.Relation) {
			r.Tags["from"], r.Tags["to"] = r.Tags["to"], r.Tags["from"]
		}, []string{"from_to_swapped"}},
		{"another number on the master", roads(), route(good...), func(d *osm.Data, r *osm.Relation) {
			r.Masters[0].Tags["ref"] = "8"
		}, []string{"master_ref"}},
	} {
		d := data(x.ways...)
		if x.edit != nil {
			x.edit(d, x.route)
		}
		if got := found(Route(d, x.route)); !slices.Equal(got, x.want) {
			t.Errorf("%s: %v, want %v", x.name, got, x.want)
		}
	}
}
