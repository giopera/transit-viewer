package check

import (
	"math"
	"strconv"
	"strings"

	"github.com/giopera/transit-viewer/backend/internal/geo"
	"github.com/giopera/transit-viewer/backend/internal/osm"
)

// step is how a way of the path is travelled.
type step struct {
	w          *osm.Way
	fromA, toA bool // it can end at the last node (from the first), or at the first
	forward    bool // chosen direction
	joined     bool // touches the previous way

}

// path follows the ways one after the other and looks for interruptions.
func (c *checker) path(ways []*osm.Way) {
	if len(ways) == 0 {
		return
	}
	c.kinds(ways)
	steps, breaks, unsplit, spurs := follow(ways)
	unsplitIssue := Issue{Code: "unsplit", Level: Warning}
	for _, i := range unsplit {
		unsplitIssue.Place(ways[i].Line[0], "w"+strconv.FormatInt(ways[i].ID, 10))
	}
	spur := Issue{Code: "spur", Level: Info}
	for _, i := range spurs {
		spur.Place(ways[i].Line[0], "w"+strconv.FormatInt(ways[i-1].ID, 10))
	}
	parts := components(ways)

	if !c.rep.Partial {
		if len(parts) > 1 {
			c.gaps(ways, parts)
		}
		// More interruptions in the list than pieces on the ground: the ways are all there, in the wrong order.
		if !c.rep.OldWay && len(breaks) > len(parts)-1 {
			i := Issue{Code: "unsorted", Level: Warning}
			for _, b := range breaks {
				i.Place(ways[b].Line[0], "w"+strconv.FormatInt(ways[b].ID, 10))
			}
			c.add(i)
		} else if !c.rep.OldWay {
			c.addIf(unsplitIssue)
			c.addIf(spur)
		}
	}
	if !c.rep.OldWay && len(breaks) <= len(parts)-1 {
		c.oneway(steps)
		c.rep.Path = join(steps)
	} else {
		for _, w := range ways {
			c.rep.Path = append(c.rep.Path, w.Line)
		}
	}
	for _, w := range ways {
		c.rep.Length += geo.Length(w.Line)
	}
}

// follow walks the ways in the order of the relation. breaks are the ways that
// do not touch the one before; unsplit those joined halfway, where the way
// should be split; spurs those that start where the previous way was entered,
// so the line goes back along it but the relation lists it once.
func follow(ways []*osm.Way) (steps []step, breaks, unsplit, spurs []int) {
	steps = make([]step, len(ways))
	exits := map[int64]bool{}   // nodes where the line can leave the previous way
	entries := map[int64]bool{} // and where it can have entered it
	for i, w := range ways {
		s := &steps[i]
		s.w = w
		nextExits, nextEntries := map[int64]bool{}, map[int64]bool{}
		if w.Closed() {
			for _, n := range w.Nodes {
				s.joined = s.joined || exits[n]
				nextExits[n] = true
			}
			s.fromA = true
			if !s.joined && i > 0 && anyIn(w.Nodes, entries) {
				s.joined = true
				spurs = append(spurs, i)
			}
			for _, n := range w.Nodes {
				if exits[n] {
					nextEntries[n] = true
				}
			}
		} else {
			a, b := w.First(), w.Last()
			from := exits
			if i > 0 && !exits[a] && !exits[b] && (entries[a] || entries[b]) {
				from = entries
				spurs = append(spurs, i)
			}
			if from[a] {
				s.joined, s.fromA = true, true
				nextExits[b], nextEntries[a] = true, true
			}
			if from[b] {
				s.joined, s.toA = true, true
				nextExits[a], nextEntries[b] = true, true
			}
			if !s.joined {
				s.fromA, s.toA = true, true
				nextExits[a], nextExits[b] = true, true
			}
		}
		if !s.joined && i > 0 {
			p := ways[i-1]
			if anyIn(w.Nodes, exits) || containsNode(p.Nodes, w.First()) || containsNode(p.Nodes, w.Last()) {
				unsplit = append(unsplit, i)
			} else {
				breaks = append(breaks, i)
			}
		}
		exits, entries = nextExits, nextEntries
	}
	// Backwards, to choose one direction for each way.
	for i := len(steps) - 1; i >= 0; i-- {
		s := &steps[i]
		if s.w.Closed() {
			s.forward = true
			continue
		}
		s.forward = s.fromA
		if i+1 < len(steps) && steps[i+1].joined && s.fromA && s.toA {
			n := steps[i+1]
			if n.w.Closed() {
				s.forward = containsNode(n.w.Nodes, s.w.Last())
			} else {
				start := n.w.First()
				if !n.forward {
					start = n.w.Last()
				}
				s.forward = s.w.Last() == start
			}
		}
	}
	return steps, breaks, unsplit, spurs
}

func anyIn(nodes []int64, set map[int64]bool) bool {
	for _, n := range nodes {
		if set[n] {
			return true
		}
	}
	return false
}

func containsNode(nodes []int64, n int64) bool {
	for _, x := range nodes {
		if x == n {
			return true
		}
	}
	return false
}

// components groups the ways that touch each other, whatever their order.
func components(ways []*osm.Way) [][]int {
	parent := make([]int, len(ways))
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	at := map[int64]int{}
	for i, w := range ways {
		parent[i] = i
		for _, n := range w.Nodes {
			if j, ok := at[n]; ok {
				parent[find(i)] = find(j)
			} else {
				at[n] = i
			}
		}
	}
	group := map[int]int{}
	var out [][]int
	for i := range ways {
		r := find(i)
		g, ok := group[r]
		if !ok {
			g = len(out)
			group[r] = g
			out = append(out, nil)
		}
		out[g] = append(out[g], i)
	}
	return out
}

// gaps reports the pieces of the path that touch nothing else, each at its
// point nearest to the pieces before it.
func (c *checker) gaps(ways []*osm.Way, parts [][]int) {
	is := Issue{Code: "gap", Level: Error}
	ends := func(p []int) (out []geo.Point) {
		for _, i := range p {
			l := ways[i].Line
			out = append(out, l[0], l[len(l)-1])
		}
		return
	}
	before := ends(parts[0])
	longest := 0.0
	for _, p := range parts[1:] {
		mine := ends(p)
		best, at := math.Inf(1), mine[0]
		for _, a := range mine {
			for _, b := range before {
				if d := geo.Dist(a, b); d < best {
					best, at = d, geo.Point{Lon: (a.Lon + b.Lon) / 2, Lat: (a.Lat + b.Lat) / 2}
				}
			}
		}
		longest = max(longest, best)
		is.Place(at, "w"+strconv.FormatInt(ways[p[0]].ID, 10))
		before = append(before, mine...)
	}
	is.Other = strconv.Itoa(int(math.Round(longest))) // metres of the longest
	c.add(is)
}

// kinds checks that the vehicle can use each way at all.
func (c *checker) kinds(ways []*osm.Way) {
	wrong := Issue{Code: "wrong_way", Level: Warning}
	closed := Issue{Code: "closed_way", Level: Warning}
	access := Issue{Code: "access", Level: Warning}
	group := osm.Group(c.r.Mode())
	for _, w := range ways {
		id := "w" + strconv.FormatInt(w.ID, 10)
		t := w.Tags
		hw, rw := t["highway"], t["railway"]
		mid := w.Line[len(w.Line)/2]
		switch {
		case t["route"] == "ferry" || t["ferry"] != "" || t["man_made"] == "pier":
		case group == "water":
			// lakes and lagoons: the path is often drawn as a plain line
		case group == "road":
			switch hw {
			case "construction", "proposed", "abandoned", "disused", "razed":
				closed.Place(mid, id)
			case "":
				if rw == "" || c.r.Mode() != "bus" || hasPrefixKey(t, "disused:highway", "abandoned:highway") {
					wrong.Place(mid, id)
				}
			case "footway", "path", "cycleway", "steps", "bridleway", "pedestrian", "platform":
				if !busAllowed(t) {
					wrong.Place(mid, id)
				}
			default:
				if v := first(t["bus"], t["psv"], t["motor_vehicle"], t["vehicle"], t["access"]); (v == "no" || v == "private") && !busAllowed(t) {
					access.Place(mid, id)
				}
			}
		default:
			switch rw {
			case "":
				wrong.Place(mid, id)
			case "construction", "proposed", "abandoned", "disused", "razed", "dismantled":
				closed.Place(mid, id)
			}
		}
	}
	c.addIf(closed)
	c.addIf(wrong)
	c.addIf(access)
}

func hasPrefixKey(t map[string]string, keys ...string) bool {
	for _, k := range keys {
		if t[k] != "" {
			return true
		}
	}
	return false
}

func first(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func busAllowed(t map[string]string) bool {
	for k, v := range t {
		if k == "bus" || k == "psv" || strings.HasPrefix(k, "bus:") || strings.HasPrefix(k, "psv:") || k == "tourist_bus" {
			if v != "no" && v != "private" {
				return true
			}
		}
		if (k == "vehicle" || k == "motor_vehicle") && (v == "yes" || v == "designated" || v == "permissive") {
			return true
		}
		if strings.HasPrefix(k, "access:") || strings.HasPrefix(k, "motor_vehicle:") {
			return true // depends on the hour or the lane
		}
	}
	return false
}

// oneway reports the ways that the line would travel against the direction of traffic.
func (c *checker) oneway(steps []step) {
	if osm.Group(c.r.Mode()) != "road" {
		return
	}
	is := Issue{Code: "oneway", Level: Warning}
	for i, s := range steps {
		certain := !(s.fromA && s.toA) || (i+1 < len(steps) && steps[i+1].joined && !steps[i+1].w.Closed())
		if s.w.Closed() || !certain {
			continue
		}
		t := s.w.Tags
		dir := t["oneway"]
		if dir == "" && (t["junction"] == "roundabout" || t["junction"] == "circular" || t["highway"] == "motorway") {
			dir = "yes"
		}
		against := (dir == "yes" || dir == "1" || dir == "true") && !s.forward || dir == "-1" && s.forward
		if against && !contraflow(t) {
			is.Place(s.w.Line[len(s.w.Line)/2], "w"+strconv.FormatInt(s.w.ID, 10))
		}
	}
	c.addIf(is)
}

// contraflow reports whether buses can go against the one-way street.
func contraflow(t map[string]string) bool {
	for k, v := range t {
		switch {
		case (k == "oneway:bus" || k == "oneway:psv") && (v == "no" || v == "-1"):
			return true
		case k == "busway" || strings.HasPrefix(k, "busway:"):
			if strings.HasPrefix(v, "opposite") || strings.HasSuffix(k, ":oneway") {
				return true
			}
			if v == "lane" && k != "busway:right" {
				return true
			}
		case (k == "bus" || k == "psv") && strings.HasPrefix(v, "opposite"):
			return true
		case strings.HasSuffix(k, ":backward") && (strings.HasPrefix(k, "bus") || strings.HasPrefix(k, "psv") || strings.HasPrefix(k, "lanes:")) && v != "no" && v != "0":
			return true
		}
	}
	return false
}

// join makes lines out of the ways, in the direction of travel.
func join(steps []step) [][]geo.Point {
	var out [][]geo.Point
	var cur []geo.Point
	for i, s := range steps {
		line := s.w.Line
		if s.w.Closed() {
			line = arc(steps, i, cur)
		} else if !s.forward {
			line = reversed(line)
		}
		if len(cur) > 0 && s.joined && len(line) > 0 {
			if cur[len(cur)-1] == line[0] {
				line = line[1:]
			}
			cur = append(cur, line...)
			continue
		}
		if len(cur) > 0 {
			out = append(out, cur)
		}
		cur = append([]geo.Point(nil), line...)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// arc is the part of a closed way (a roundabout) between where the line enters
// and where it leaves; all of it at the ends of the line.
func arc(steps []step, i int, cur []geo.Point) []geo.Point {
	w := steps[i].w
	n := len(w.Line) - 1
	in, out := -1, -1
	if len(cur) > 0 && steps[i].joined {
		for k := 0; k < n; k++ {
			if w.Line[k] == cur[len(cur)-1] {
				in = k
			}
		}
	}
	if i+1 < len(steps) && steps[i+1].joined {
		x := steps[i+1].w
		for k := 0; k < n; k++ {
			if w.Nodes[k] == x.First() || w.Nodes[k] == x.Last() || (x.Closed() && containsNode(x.Nodes, w.Nodes[k])) {
				out = k
				break
			}
		}
	}
	if in < 0 && out < 0 {
		return w.Line
	}
	if in < 0 {
		in = out
	}
	if out < 0 {
		out = in
	}
	res := []geo.Point{w.Line[in]}
	for k := in; ; {
		k = (k + 1) % n
		res = append(res, w.Line[k])
		if k == out {
			return res
		}
	}
}

func reversed(l []geo.Point) []geo.Point {
	out := make([]geo.Point, len(l))
	for i, p := range l {
		out[len(l)-1-i] = p
	}
	return out
}
