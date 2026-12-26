// Package check verifies OSM public transport relations by themselves, without
// any timetable: whether the path is continuous and can be driven, whether the
// stops are really stops and follow the path, whether the tags agree.
//
// It only reads OSM. Nothing here edits it.
package check

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/giopera/transit-viewer/backend/internal/geo"
	"github.com/giopera/transit-viewer/backend/internal/osm"
	"github.com/giopera/transit-viewer/backend/internal/textx"
)

// Levels, from the most serious.
const (
	Error   = "error"   // the relation cannot be used as it is
	Warning = "warning" // something is wrong
	Info    = "info"    // could be better
	OK      = "ok"
)

// Issue is one problem of one relation.
type Issue struct {
	Code    string       `json:"code"`
	Level   string       `json:"level"`
	Count   int          `json:"n,omitempty"`
	At      [][2]float64 `json:"at,omitempty"`      // where
	Objects []string     `json:"objects,omitempty"` // OSM objects: w123, n456
	OSM     string       `json:"osm,omitempty"`     // value on OSM
	Other   string       `json:"other,omitempty"`   // the value it does not agree with
}

const maxPlaces = 20

// Place adds one occurrence.
func (i *Issue) Place(p geo.Point, object string) {
	i.Count++
	if len(i.At) < maxPlaces && (p != geo.Point{}) {
		i.At = append(i.At, [2]float64{geo.Round(p.Lon), geo.Round(p.Lat)})
	}
	if object != "" && len(i.Objects) < maxPlaces && !slices.Contains(i.Objects, object) {
		i.Objects = append(i.Objects, object)
	}
}

// Report is the outcome for a relation, with what the comparison needs.
type Report struct {
	Issues  []Issue
	Path    [][]geo.Point // the ways, in order, joined where they touch
	Stops   []Stop
	OldWay  bool // both directions in one relation (public transport scheme 1)
	Partial bool // some members are outside the extract
	Length  float64
}

// Health is the worst level among the issues.
func (r *Report) Health() string { return Health(r.Issues) }

func Health(issues []Issue) string {
	h := OK
	for _, i := range issues {
		if rank(i.Level) > rank(h) {
			h = i.Level
		}
	}
	return h
}

func rank(l string) int { return slices.Index([]string{OK, Info, Warning, Error}, l) }

type checker struct {
	d   *osm.Data
	r   *osm.Relation
	rep *Report
}

func (c *checker) add(i Issue) { c.rep.Issues = append(c.rep.Issues, i) }

func (c *checker) addIf(i Issue) {
	if i.Count > 0 {
		c.add(i)
	}
}

// Route checks one route relation.
func Route(d *osm.Data, r *osm.Relation) *Report {
	c := &checker{d: d, r: r, rep: &Report{}}
	if len(r.Members) == 0 {
		c.add(Issue{Code: "empty", Level: Error})
		return c.rep
	}
	ways := c.members()
	c.path(ways)
	c.stopsOnPath(ways)
	c.tags()
	c.masters()
	slices.SortStableFunc(c.rep.Issues, func(a, b Issue) int { return rank(b.Level) - rank(a.Level) })
	return c.rep
}

// members sorts the members into ways of the path and stops, and checks roles.
func (c *checker) members() []*osm.Way {
	var ways []*osm.Way
	badRole := Issue{Code: "bad_role", Level: Info}
	notStop := Issue{Code: "not_a_stop", Level: Warning}
	closed := Issue{Code: "closed_stop", Level: Warning}
	missing := 0
	directions := 0
	for _, m := range c.r.Members {
		switch {
		case m.Type == 'w' && !osm.IsStop(m.Role):
			w := c.d.Ways[m.ID]
			if w == nil || len(w.Line) == 0 || len(w.Line) != len(w.Nodes) || len(w.Nodes) < 2 {
				missing++
				continue
			}
			if w.Tags["public_transport"] == "platform" || w.Tags["highway"] == "platform" || w.Tags["railway"] == "platform" {
				c.rep.Stops = append(c.rep.Stops, wayStop(w, "platform"))
				badRole.Place(w.Line[0], object(m))
				continue
			}
			switch m.Role {
			case "forward", "backward":
				directions++
			case "", "route", "hail_and_ride", "both":
			default:
				if !strings.HasPrefix(m.Role, "alternative") && m.Role != "line" && m.Role != "section" {
					badRole.Place(w.Line[0], object(m))
				}
			}
			ways = append(ways, w)
		case m.Type == 'w':
			w := c.d.Ways[m.ID]
			if w == nil || len(w.Line) == 0 {
				missing++
				continue
			}
			s := wayStop(w, m.Role)
			c.rep.Stops = append(c.rep.Stops, s)
			checkStop(s, m, &notStop, &closed)
		case m.Type == 'n' || m.Type == 'r':
			from := c.d.Nodes
			if m.Type == 'r' {
				from = c.d.Areas
			}
			n := from[m.ID]
			if n == nil {
				if m.Type == 'n' {
					missing++
				}
				continue
			}
			ok, _ := osm.StopTags(n.Tags)
			if !osm.IsStop(m.Role) {
				if !ok || m.Type == 'r' {
					continue // junctions, names: harmless
				}
				badRole.Place(n.Point, object(m))
			} else if !osm.StopRoles[m.Role] {
				badRole.Place(n.Point, object(m))
			}
			s := Stop{ID: n.ID, Type: m.Type, Point: n.Point, Name: name(n.Tags), Ref: stopRef(n.Tags), Codes: codes(n.Tags),
				OnRoad: !strings.Contains(m.Role, "platform") && n.Tags["public_transport"] != "platform"}
			c.rep.Stops = append(c.rep.Stops, s)
			checkStop(s, m, &notStop, &closed, n.Tags)
		}
	}
	c.rep.Partial = missing > 0
	v2 := c.r.Tags["public_transport:version"] == "2"
	c.rep.OldWay = directions > 0 && !v2
	if c.rep.OldWay {
		c.add(Issue{Code: "old_scheme", Level: Info, Count: directions})
	} else if directions > 0 {
		c.add(Issue{Code: "direction_roles", Level: Info, Count: directions})
	}
	if missing > 0 {
		c.add(Issue{Code: "outside", Level: Info, Count: missing})
	}
	if len(ways) == 0 && missing == 0 {
		c.add(Issue{Code: "no_ways", Level: Warning})
	}
	if len(c.rep.Stops) == 0 && missing == 0 {
		c.add(Issue{Code: "no_stops", Level: Warning})
	}
	c.addIf(notStop)
	c.addIf(closed)
	c.addIf(badRole)
	return ways
}

func checkStop(s Stop, m osm.Member, notStop, closed *Issue, tags ...map[string]string) {
	if len(tags) == 0 {
		return // an area with the role of platform is one, however it is tagged
	}
	ok, gone := osm.StopTags(tags[0])
	switch {
	case gone:
		closed.Place(s.Point, object(m))
	case !ok:
		notStop.Place(s.Point, object(m))
	}
}

func object(m osm.Member) string { return string(m.Type) + strconv.FormatInt(m.ID, 10) }

var hexColour = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

var namedColours = strings.Fields("black silver gray grey white maroon red purple fuchsia magenta green lime olive yellow navy blue teal aqua cyan orange brown pink gold violet indigo turquoise lightblue darkblue darkgreen lightgreen darkred salmon coral crimson khaki beige tan chocolate orchid plum skyblue steelblue royalblue seagreen forestgreen limegreen darkorange tomato firebrick deepskyblue dodgerblue lightgray lightgrey darkgray darkgrey")

func (c *checker) tags() {
	t := c.r.Tags
	mode := c.r.Mode()
	if c.r.Ref() == "" && mode != "ferry" && mode != "funicular" && mode != "train" {
		c.add(Issue{Code: "no_ref", Level: Warning})
	}
	if t["operator"] == "" && t["network"] == "" {
		c.add(Issue{Code: "no_operator", Level: Info})
	}
	if v := t["colour"]; v != "" && !hexColour.MatchString(v) && !slices.Contains(namedColours, strings.ToLower(v)) {
		c.add(Issue{Code: "bad_colour", Level: Warning, OSM: v})
	}
	if v := t["fixme"] + t["FIXME"]; v != "" {
		c.add(Issue{Code: "fixme", Level: Info, OSM: v})
	}
	if c.rep.OldWay {
		return
	}
	if t["from"] == "" || t["to"] == "" {
		c.add(Issue{Code: "no_from_to", Level: Info})
	}
	seq := c.rep.Sequence()
	if len(seq) < 2 || c.rep.Partial {
		return
	}
	first, last := seq[0].Name, seq[len(seq)-1].Name
	// "from" is often the town or the district: one end that does not agree says nothing.
	if !textx.SameName(t["from"], first) && !textx.SameName(t["to"], last) {
		if t["from"] != "" && t["to"] != "" && first != "" && last != "" && textx.SameName(t["from"], last) && textx.SameName(t["to"], first) {
			c.add(Issue{Code: "from_to_swapped", Level: Warning, OSM: t["from"] + " → " + t["to"], Other: first + " → " + last})
		} else {
			c.add(Issue{Code: "from_to", Level: Info, OSM: t["from"] + " → " + t["to"], Other: first + " → " + last})
		}
	}
}

func (c *checker) masters() {
	r := c.r
	if len(r.Masters) == 0 {
		if !c.rep.OldWay && r.Ref() != "" && r.Mode() != "train" && r.Mode() != "ferry" {
			c.add(Issue{Code: "no_master", Level: Info})
		}
		return
	}
	if len(r.Masters) > 1 {
		i := Issue{Code: "many_masters", Level: Info}
		for _, m := range r.Masters {
			i.Place(geo.Point{}, "r"+strconv.FormatInt(m.ID, 10))
		}
		c.add(i)
	}
	for _, m := range r.Masters {
		o := []string{"r" + strconv.FormatInt(m.ID, 10)}
		if v := m.Tags["route_master"]; v != "" && osm.Group(v) != osm.Group(r.Mode()) {
			c.add(Issue{Code: "master_mode", Level: Warning, OSM: r.Mode(), Other: v, Objects: o})
		}
		if v := m.Tags["ref"]; v != "" && r.Ref() != "" && textx.Ref(v) != textx.Ref(r.Ref()) {
			i := Issue{Code: "master_ref", Level: Warning, OSM: r.Ref(), Other: v, Objects: o}
			if textx.RefBase(v) == textx.RefBase(r.Ref()) {
				i.Level = Info // 43A is a variant of 43
			}
			c.add(i)
		}
	}
}
