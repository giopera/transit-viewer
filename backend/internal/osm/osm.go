// Package osm holds the public transport objects of OpenStreetMap in memory:
// the route relations, their ordered members and the stops.
package osm

import (
	"strings"
	"time"

	"github.com/giopera/transit-viewer/backend/internal/geo"
)

// Member of a relation. Type is 'n', 'w' or 'r'.
type Member struct {
	Type byte
	ID   int64
	Role string
}

// Relation is a route or a route_master.
type Relation struct {
	ID      int64
	Version int
	Time    time.Time
	Tags    map[string]string
	Members []Member
	Point   geo.Point
	Masters []*Relation // of a route
}

// Way that is a member of some relation.
type Way struct {
	ID    int64
	Tags  map[string]string
	Nodes []int64
	Line  []geo.Point // empty when a node is missing from the extract
}

// Closed reports whether the way ends where it starts.
func (w *Way) Closed() bool { return len(w.Nodes) > 2 && w.Nodes[0] == w.Nodes[len(w.Nodes)-1] }

// First and Last are the end nodes.
func (w *Way) First() int64 { return w.Nodes[0] }
func (w *Way) Last() int64  { return w.Nodes[len(w.Nodes)-1] }

// Node that is a member of some relation, or a stop.
type Node struct {
	ID   int64
	Tags map[string]string
	geo.Point
}

// Data is everything the checks read.
type Data struct {
	Routes  []*Relation
	Masters []*Relation
	Ways    map[int64]*Way
	Nodes   map[int64]*Node
	Areas   map[int64]*Node // relations that are members: platforms as multipolygons, stop areas
}

// Modes are the values of route=* that are public transport here.
var Modes = map[string]bool{"bus": true, "trolleybus": true, "tram": true, "light_rail": true, "subway": true, "train": true,
	"ferry": true, "funicular": true, "monorail": true, "share_taxi": true}

// Group puts together the modes that sources often exchange.
func Group(mode string) string {
	switch mode {
	case "bus", "trolleybus", "share_taxi":
		return "road"
	case "ferry":
		return "water"
	}
	return "rail"
}

// Ref is the number of the line.
func (r *Relation) Ref() string { return strings.TrimSpace(r.Tags["ref"]) }

// Mode is the value of route=*.
func (r *Relation) Mode() string { return r.Tags["route"] }

// IsStop reports whether the role says that the member is a stop.
func IsStop(role string) bool {
	return strings.Contains(role, "platform") || strings.Contains(role, "stop") && role != "stop_area" || role == "station" || role == "terminal"
}

// StopRoles are the roles of stops defined on the wiki.
var StopRoles = map[string]bool{"stop": true, "stop_entry_only": true, "stop_exit_only": true,
	"platform": true, "platform_entry_only": true, "platform_exit_only": true}

// StopTags reports whether an object is tagged as a place where vehicles stop,
// and whether it is tagged as one no longer used.
func StopTags(t map[string]string) (ok, closed bool) {
	switch {
	case t["public_transport"] != "", t["highway"] == "bus_stop", t["highway"] == "platform", t["amenity"] == "bus_station", t["amenity"] == "ferry_terminal",
		t["railway"] == "tram_stop", t["railway"] == "station", t["railway"] == "halt", t["railway"] == "stop", t["railway"] == "platform":
		return true, false
	}
	for k := range t {
		for _, p := range []string{"disused:", "abandoned:", "removed:", "razed:", "was:"} {
			if r, ok := strings.CutPrefix(k, p); ok && (r == "highway" || r == "public_transport" || r == "railway") {
				return false, true
			}
		}
	}
	return false, false
}
