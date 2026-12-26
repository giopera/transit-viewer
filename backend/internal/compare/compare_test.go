package compare

import (
	"slices"
	"testing"

	"github.com/giopera/transit-viewer/backend/internal/check"
	"github.com/giopera/transit-viewer/backend/internal/feeds"
	"github.com/giopera/transit-viewer/backend/internal/geo"
	"github.com/giopera/transit-viewer/backend/internal/osm"
)

func pt(n int) geo.Point { return geo.Point{Lon: 12.4 + float64(n)*0.005, Lat: 41.9} }

var names = []string{"Piazza Roma", "Via Milano", "Via Torino", "Via Napoli", "Ospedale", "Stazione"}

// timetable has the line 7 with six stops, 400 metres apart, and the line 9 far from it.
func timetable() *feeds.Data {
	d := &feeds.Data{Lines: []feeds.Line{{IDs: []string{"r7"}, Ref: "7", Name: "Roma - Stazione", Mode: "bus", Operator: "Azienda"},
		{IDs: []string{"r9"}, Ref: "9", Name: "Altra", Mode: "bus", Operator: "Azienda"}}}
	a, b := feeds.Pattern{Line: 0, Trips: 10, Share: 1}, feeds.Pattern{Line: 1, Trips: 10, Share: 1}
	for i, n := range names {
		d.Stops = append(d.Stops, feeds.Stop{ID: n, Name: n, Point: pt(i)})
		a.Stops = append(a.Stops, int32(i))
	}
	for i, n := range names {
		p := pt(i)
		p.Lat += 0.1
		d.Stops = append(d.Stops, feeds.Stop{ID: "x" + n, Name: "Altra " + n, Point: p})
		b.Stops = append(b.Stops, int32(len(names)+i))
	}
	d.Patterns = []feeds.Pattern{a, b}
	return d
}

func allTrue() feeds.Trust {
	return feeds.Trust{Positions: true, StopNames: true, StopCodes: true, Sequences: true, LineRefs: true, LineNames: true, Operators: true, IDs: true, Complete: true}
}

// relation follows the line with the stops given.
func relation(id int64, ref string, d *osm.Data, stops ...int) *osm.Relation {
	r := &osm.Relation{ID: id, Point: pt(stops[0]), Tags: map[string]string{"type": "route", "route": "bus", "ref": ref, "operator": "Azienda", "name": "Bus " + ref}}
	for _, n := range stops {
		r.Members = append(r.Members, osm.Member{Type: 'n', ID: int64(n + 1), Role: "platform"})
	}
	w := &osm.Way{ID: 1, Tags: map[string]string{"highway": "primary"}}
	for i := range names {
		w.Nodes = append(w.Nodes, int64(1000+i))
		w.Line = append(w.Line, pt(i))
	}
	d.Ways[1] = w
	r.Members = append(r.Members, osm.Member{Type: 'w', ID: 1})
	d.Routes = append(d.Routes, r)
	return r
}

func mapData() *osm.Data {
	d := &osm.Data{Ways: map[int64]*osm.Way{}, Nodes: map[int64]*osm.Node{}, Areas: map[int64]*osm.Node{}}
	for i, n := range names {
		d.Nodes[int64(i+1)] = &osm.Node{ID: int64(i + 1), Point: pt(i), Tags: map[string]string{"highway": "bus_stop", "name": n}}
	}
	return d
}

func run(d *osm.Data, trust feeds.Trust) (row *Row, all []*Row) {
	res := Run(Input{OSM: d, Sources: []*Source{NewSource(&feeds.Feed{ID: "test", Trust: trust}, timetable())}})
	return res.Rows[0], res.Rows
}

func has(r *Row, code string) bool {
	return slices.ContainsFunc(r.Issues, func(i check.Issue) bool { return i.Code == code })
}

func TestSame(t *testing.T) {
	d := mapData()
	relation(1, "7", d, 0, 1, 2, 3, 4, 5)
	r, all := run(d, allTrue())
	if r.Match != Same || r.Line == nil || r.Line.Ref != "7" {
		t.Fatalf("%s %+v %+v", r.Match, r.Line, r.Issues)
	}
	// The line 9 is not on OSM.
	if len(all) != 2 || all[1].Match != FeedOnly || all[1].Ref != "9" {
		t.Errorf("missing lines: %+v", all[1:])
	}
}

func TestMissingStop(t *testing.T) {
	d := mapData()
	relation(1, "7", d, 0, 1, 3, 4, 5)
	r, _ := run(d, allTrue())
	if r.Match != Differs || !has(r, "stops_missing") {
		t.Fatalf("%s %+v", r.Match, r.Issues)
	}
	i := slices.IndexFunc(r.Stops, func(s StopRow) bool { return s.State == "missing" })
	if i < 0 || r.Stops[i].Feed != "Via Torino" {
		t.Errorf("stops: %+v", r.Stops)
	}

	// The same feed, when its sequences cannot be trusted, says nothing about the stops.
	trust := allTrue()
	trust.Sequences = false
	if r, _ := run(d, trust); r.Match != Same || has(r, "stops_missing") {
		t.Errorf("untrusted sequences: %s %+v", r.Match, r.Issues)
	}
}

func TestNames(t *testing.T) {
	d := mapData()
	d.Nodes[3].Tags["name"] = "Largo Garibaldi"
	relation(1, "7", d, 0, 1, 2, 3, 4, 5)
	if r, _ := run(d, allTrue()); !has(r, "stop_names") {
		t.Errorf("another name: %+v", r.Issues)
	}
	trust := allTrue()
	trust.StopNames = false
	if r, _ := run(d, trust); has(r, "stop_names") {
		t.Errorf("untrusted names: %+v", r.Issues)
	}
}

func TestWrongNumber(t *testing.T) {
	d := mapData()
	relation(1, "8", d, 0, 1, 2, 3, 4, 5)
	r, _ := run(d, allTrue())
	if !has(r, "ref_differs") || r.Match != Differs {
		t.Errorf("%s %+v", r.Match, r.Issues)
	}
}
