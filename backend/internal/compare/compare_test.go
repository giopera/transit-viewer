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
	d := &feeds.Data{Lines: []feeds.Line{{IDs: []string{"r7"}, Ref: "7", Name: "Roma - Stazione", Mode: "bus", Operator: "Tramvie Romane"},
		{IDs: []string{"r9"}, Ref: "9", Name: "Altra", Mode: "bus", Operator: "Tramvie Romane"}}}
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
	r := &osm.Relation{ID: id, Point: pt(stops[0]), Tags: map[string]string{"type": "route", "route": "bus", "ref": ref, "operator": "Tramvie Romane", "name": "Bus " + ref}}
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

// A relation found by its path, with one stop or none, does not agree with a timetable that has six.
func TestNoStops(t *testing.T) {
	for _, stops := range [][]int{{}, {2}} {
		d := mapData()
		relation(1, "7", d, append([]int{0}, stops...)...).Members = nil
		r := d.Routes[0]
		for _, n := range stops {
			r.Members = append(r.Members, osm.Member{Type: 'n', ID: int64(n + 1), Role: "platform"})
		}
		r.Members = append(r.Members, osm.Member{Type: 'w', ID: 1})
		x, _ := run(d, allTrue())
		if x.Line == nil || x.Line.Ref != "7" || x.Match != Differs || !has(x, "stops_missing") || has(x, "stops_extra") {
			t.Fatalf("%d stops: %s %+v %+v", len(stops), x.Match, x.Line, x.Issues)
		}
		ok := 0
		for _, s := range x.Stops {
			if s.State == "ok" {
				ok++
			}
		}
		if ok != len(stops) || len(x.Stops) != len(names) {
			t.Errorf("%d stops: %+v", len(stops), x.Stops)
		}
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

func TestOtherCompany(t *testing.T) {
	trust := allTrue()
	trust.LineRefs = false // as in the feeds of the trains
	for _, x := range []struct{ mode, operator, want string }{
		{"train", "Tramvie Romane", Same},
		{"train", "ÖBB-Personenverkehr AG", NoData},
		{"train", "Rete Ferroviaria Italiana", Same},
		{"bus", "Vecchia Società", Same},
	} {
		d, f := mapData(), timetable()
		r := relation(1, "NJ 40235", d, 0, 1, 2, 3, 4, 5)
		r.Tags["route"], r.Tags["operator"] = x.mode, x.operator
		f.Lines[0].Mode = x.mode
		row := Run(Input{OSM: d, Sources: []*Source{NewSource(&feeds.Feed{ID: "test", Name: "Ferrovie Romane", Trust: trust}, f)}}).Rows[0]
		if row.Match != x.want {
			t.Errorf("%s of %s: %s, want %s", x.mode, x.operator, row.Match, x.want)
		}
	}
}

func TestPoint(t *testing.T) {
	d := mapData()
	r := relation(1, "7", d, 0, 1, 2, 3, 4, 5)
	r.Point = geo.Point{Lon: 13, Lat: 42.5} // centre of an area with a bend in it
	row, _ := run(d, allTrue())
	if x := geo.ToLine(row.Point, row.Lines[0]); x > 1 {
		t.Errorf("the point is %.0f metres from the path", x)
	}
}
