package check

import (
	"slices"
	"strconv"
	"strings"

	"github.com/giopera/transit-viewer/backend/internal/geo"
	"github.com/giopera/transit-viewer/backend/internal/osm"
	"github.com/giopera/transit-viewer/backend/internal/textx"
)

// Stop is a stop of a relation, as OSM has it.
type Stop struct {
	Type byte
	ID   int64
	geo.Point
	Name   string
	Ref    string   // the number on the pole
	Codes  []string // every tag that could hold it
	OnRoad bool     // stop_position: the point on the road, not the pole
}

// Object is the OSM object, like n123.
func (s *Stop) Object() string { return string(s.Type) + strconv.FormatInt(s.ID, 10) }

func name(t map[string]string) string {
	if t["name"] != "" {
		return t["name"]
	}
	return t["official_name"]
}

func stopRef(t map[string]string) string {
	if t["ref"] != "" {
		return t["ref"]
	}
	return t["local_ref"]
}

func codes(t map[string]string) []string {
	var out []string
	for k, v := range t {
		if k == "ref" || k == "local_ref" || k == "gtfs:stop_code" || strings.HasPrefix(k, "ref:") {
			for _, x := range strings.Split(v, ";") {
				if x = strings.TrimSpace(x); x != "" && !slices.Contains(out, x) {
					out = append(out, x)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func wayStop(w *osm.Way, role string) Stop {
	var p geo.Point
	pts := w.Line
	if w.Closed() {
		pts = pts[1:]
	}
	for _, x := range pts {
		p.Lon += x.Lon / float64(len(pts))
		p.Lat += x.Lat / float64(len(pts))
	}
	return Stop{Type: 'w', ID: w.ID, Point: p, Name: name(w.Tags), Ref: stopRef(w.Tags), Codes: codes(w.Tags)}
}

// Sequence is the list of places where the line stops: the platform and the
// stop position of the same stop count once.
func (r *Report) Sequence() []Stop {
	var poles, road []int
	for i := range r.Stops {
		if r.Stops[i].OnRoad {
			road = append(road, i)
		} else {
			poles = append(poles, i)
		}
	}
	if len(poles) == 0 || len(road) == 0 {
		return slices.Clone(r.Stops)
	}
	// Some relations list all the positions first and all the platforms after, or the reverse.
	blocks := len(road) > 1 && len(poles) > 1 && (road[len(road)-1] < poles[0] || poles[len(poles)-1] < road[0])
	pair := make([]int, len(poles)) // position joined to each pole, or -1
	for i := range pair {
		pair[i] = -1
	}
	after := make([][]int, len(poles)+1) // positions without a pole, after so many poles
	prev := -1                           // pole of the previous position
	for _, s := range road {
		best, at := 1e9, -1
		for p, i := range poles {
			if pair[p] >= 0 || (p < prev && !blocks) {
				continue
			}
			d := geo.Dist(r.Stops[s].Point, r.Stops[i].Point)
			limit := 45.0
			if r.Stops[s].Name != "" && textx.Fold(r.Stops[s].Name) == textx.Fold(r.Stops[i].Name) {
				limit = 120
			}
			if d > limit {
				continue
			}
			// A line can pass twice at a stop: prefer the one in the right place.
			if gap := p - prev; gap > 1 {
				d += float64(gap-1) * 15
			} else if gap < 0 {
				d += 200
			}
			if d < best {
				best, at = d, p
			}
		}
		if at >= 0 {
			pair[at], prev = s, at
			continue
		}
		n := prev + 1
		if !blocks {
			for n < len(poles) && poles[n] < s {
				n++
			}
		}
		after[n] = append(after[n], s)
	}
	var out []Stop
	for n := 0; n <= len(poles); n++ {
		if n > 0 {
			s := r.Stops[poles[n-1]]
			if j := pair[n-1]; j >= 0 {
				if s.Name == "" {
					s.Name = r.Stops[j].Name
				}
				for _, x := range r.Stops[j].Codes {
					if !slices.Contains(s.Codes, x) {
						s.Codes = append(slices.Clone(s.Codes), x)
					}
				}
				if s.Ref == "" {
					s.Ref = r.Stops[j].Ref
				}
			}
			out = append(out, s)
		}
		for _, i := range after[n] {
			out = append(out, r.Stops[i])
		}
	}
	return out
}

// stopsOnPath checks that the stops are near the path and in its order.
func (c *checker) stopsOnPath(ways []*osm.Way) {
	noName := Issue{Code: "stop_no_name", Level: Info}
	seq := c.rep.Sequence()
	for i := range seq {
		if seq[i].Name == "" {
			noName.Place(seq[i].Point, seq[i].Object())
		}
	}
	c.addIf(noName)
	if len(ways) == 0 || len(seq) == 0 || c.rep.Partial {
		return
	}
	limit := 60.0
	if osm.Group(c.r.Mode()) != "road" {
		limit = 250 // stations are large, and often drawn as one point
	}
	far := Issue{Code: "stop_far", Level: Warning}
	for i := range seq {
		best := 1e18
		for _, l := range c.rep.Path {
			best = min(best, geo.ToLine(seq[i].Point, l))
		}
		if best > limit {
			far.Place(seq[i].Point, seq[i].Object())
		}
	}
	c.addIf(far)

	// Order: only when the path is one line that is read in one direction.
	if len(c.rep.Path) != 1 || c.rep.OldWay || osm.Group(c.r.Mode()) == "water" {
		return
	}
	wrong := outOfOrder(seq, c.rep.Path[0], limit)
	if len(wrong) == 0 {
		return
	}
	if len(wrong) > 2 {
		rev := slices.Clone(c.rep.Path[0])
		slices.Reverse(rev)
		if back := outOfOrder(seq, rev, limit); len(back) < len(wrong)/2 {
			c.add(Issue{Code: "path_reversed", Level: Warning})
			return
		}
	}
	i := Issue{Code: "stop_order", Level: Warning}
	for _, s := range wrong {
		i.Place(seq[s].Point, seq[s].Object())
	}
	c.add(i)
}

// outOfOrder returns the stops met along the line only before the stop that precedes them.
func outOfOrder(seq []Stop, line []geo.Point, limit float64) []int {
	along := make([]float64, len(line))
	for i := 1; i < len(line); i++ {
		along[i] = along[i-1] + geo.Dist(line[i-1], line[i])
	}
	const slack = 60 // two poles facing each other, a stop drawn a little too far
	var wrong []int
	at := 0.0
	for s := range seq {
		dist := make([]float64, len(line)-1)
		pos := make([]float64, len(line)-1)
		best := 1e18
		for i := 1; i < len(line); i++ {
			d, t := geo.ToSegment(seq[s].Point, line[i-1], line[i])
			dist[i-1], pos[i-1] = d, along[i-1]+t*(along[i]-along[i-1])
			best = min(best, d)
		}
		if best > limit {
			continue
		}
		next := -1.0
		for i := range dist {
			if dist[i] <= max(best+30, 40) && pos[i] >= at-slack && (next < 0 || pos[i] < next) {
				next = pos[i]
			}
		}
		if next < 0 {
			wrong = append(wrong, s)
			continue
		}
		at = max(at, next)
	}
	return wrong
}
