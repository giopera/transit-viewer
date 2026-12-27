package compare

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/giopera/transit-viewer/backend/internal/feeds"
	"github.com/giopera/transit-viewer/backend/internal/geo"
	"github.com/giopera/transit-viewer/backend/internal/osm"
	"github.com/giopera/transit-viewer/backend/internal/textx"
)

// Source is a feed ready to be searched.
type Source struct {
	Feed *feeds.Feed
	Data *feeds.Data

	grid  map[geo.Cell][]int32 // stops by place
	at    [][]int32            // patterns by stop
	refs  []string             // line numbers, folded
	lines [][]int32            // patterns by line
	known map[string]bool      // the refs, as a set
	box   box
}

// box is an area, to skip the feeds of other regions.
type box struct{ minLon, minLat, maxLon, maxLat float64 }

func newBox() box { return box{180, 90, -180, -90} }

func (b *box) add(p geo.Point) {
	b.minLon, b.maxLon = min(b.minLon, p.Lon), max(b.maxLon, p.Lon)
	b.minLat, b.maxLat = min(b.minLat, p.Lat), max(b.maxLat, p.Lat)
}

func (b *box) near(o box) bool {
	const margin = 0.01
	return b.minLon-margin <= o.maxLon && o.minLon <= b.maxLon+margin && b.minLat-margin <= o.maxLat && o.minLat <= b.maxLat+margin
}

// NewSource indexes a feed.
func NewSource(f *feeds.Feed, d *feeds.Data) *Source {
	s := &Source{Feed: f, Data: d, grid: map[geo.Cell][]int32{}, at: make([][]int32, len(d.Stops)), lines: make([][]int32, len(d.Lines)), known: map[string]bool{}, box: newBox()}
	for i := range d.Stops {
		c := geo.CellOf(d.Stops[i].Point)
		s.grid[c] = append(s.grid[c], int32(i))
		s.box.add(d.Stops[i].Point)
	}
	for i := range d.Patterns {
		p := &d.Patterns[i]
		for _, x := range p.Stops {
			if l := s.at[x]; len(l) == 0 || l[len(l)-1] != int32(i) {
				s.at[x] = append(l, int32(i))
			}
		}
		s.lines[p.Line] = append(s.lines[p.Line], int32(i))
	}
	for i := range d.Lines {
		r := textx.Ref(d.Lines[i].Ref)
		s.refs = append(s.refs, r)
		s.known[r] = true
	}
	return s
}

// radius within which a stop of the feed can be the one on OSM, in metres.
func (s *Source) radius(mode string) float64 {
	switch g := osm.Group(mode); {
	case g == "rail" && mode != "tram":
		return 390 // one point for a whole station
	case g == "water" || !s.Feed.Trust.Positions:
		return 300
	}
	return 110
}

// place is a stop to look for: of an OSM relation, or of another feed.
type place struct {
	geo.Point
	name  string
	codes []string
}

// pair joins the stop a of the relation to the stop b of the pattern.
type pair struct {
	a, b int
	dist float64
}

// candidate is a sequence of stops that could be the relation.
type candidate struct {
	src     *Source
	pattern int32
	pairs   []pair
	sameRef bool    // or a variant of it
	sim     float64 // share of the stops that agree, 0 to 1
	score   float64
}

func (c *candidate) line() *feeds.Line { return &c.src.Data.Lines[c.src.Data.Patterns[c.pattern].Line] }

// query is what is looked for.
type query struct {
	mode, ref string
	operator  string
	stops     []place
	path      []geo.Point // points along the path, when there are no stops
	any       bool        // the stops are of both directions
}

// find returns the best sequence of stops of a source, or nil.
func (s *Source) find(q *query) *candidate {
	group := osm.Group(q.mode)
	radius := s.radius(q.mode)
	ref, base := textx.Ref(q.ref), textx.RefBase(q.ref)
	exact := s.known[ref] // the feed has this very number
	useRef := ref != "" && s.Feed.Trust.LineRefs
	votes := map[int32]int{}
	usable := func(p int32) bool { return osm.Group(s.Data.Lines[s.Data.Patterns[p].Line].Mode) == group }

	points, near := q.stops, radius
	byPath := len(q.stops) < 2
	if byPath {
		points = nil
		for _, p := range q.path {
			points = append(points, place{Point: p})
		}
		near = min(radius, 120)
	}
	seenStop := map[int32]bool{}
	for i := range points {
		seen := map[int32]bool{} // one vote for each stop of the relation
		geo.Around(points[i].Point, func(c geo.Cell) {
			for _, x := range s.grid[c] {
				if byPath && seenStop[x] || geo.Dist(points[i].Point, s.Data.Stops[x].Point) > near {
					continue
				}
				seenStop[x] = true
				for _, p := range s.at[x] {
					if byPath || !seen[p] {
						seen[p] = true
						votes[p]++
					}
				}
			}
		})
	}
	// Without a number to confirm it, the train of another company that calls at
	// the same stations is another train. Buses are left out: there OSM often has
	// the company that ran the line before. RFI owns the tracks and runs no trains.
	stranger := func(op string) bool {
		return group == "rail" && !s.Feed.Trust.LineRefs && op != "" && q.operator != "" && !strings.Contains(textx.Fold(q.operator), "rete ferroviaria") &&
			!textx.SameCompany(op, q.operator) && !textx.SameCompany(s.Feed.Name, q.operator)
	}
	type rough struct {
		p       int32
		v       float64
		sameRef bool
	}
	var list []rough
	for p, v := range votes {
		if v < 2 || !usable(p) || stranger(s.Data.Lines[s.Data.Patterns[p].Line].Operator) {
			continue
		}
		pt := &s.Data.Patterns[p]
		same := useRef && (s.refs[pt.Line] == ref || !exact && s.refs[pt.Line] == base)
		n := float64(len(pt.Stops))
		share := float64(v) / max(n, 1)
		if !byPath {
			share = 2 * min(float64(v), n) / (n + float64(len(q.stops)))
			if q.any {
				share = min(1, float64(v)/n)
			}
		}
		if !same && share < 0.55 || same && share < 0.25 {
			continue
		}
		if same {
			share += 1
		}
		list = append(list, rough{p, share + 0.05*float64(pt.Share), same})
	}
	slices.SortFunc(list, func(a, b rough) int { return cmp.Or(cmp.Compare(b.v, a.v), cmp.Compare(a.p, b.p)) })
	list = list[:min(len(list), 16)]

	var best *candidate
	for _, l := range list {
		c := &candidate{src: s, pattern: l.p, sameRef: l.sameRef}
		pt := &s.Data.Patterns[l.p]
		if byPath {
			c.sim = min(1, float64(votes[l.p])/float64(len(pt.Stops)))
			if !l.sameRef || c.sim < 0.7 || len(pt.Stops) < 3 {
				continue
			}
			c.pairs = align(q.stops, s.stopsOf(pt), radius) // the only stop, if there is one
		} else {
			c.pairs = align(q.stops, s.stopsOf(pt), radius)
			n, m := float64(len(q.stops)), float64(len(pt.Stops))
			c.sim = 2 * float64(len(c.pairs)) / (n + m)
			k := float64(len(c.pairs))
			if q.any {
				c.sim = k / m
			}
			switch {
			case k < 2:
				continue
			case l.sameRef:
				if k < 0.35*min(n, m) || k < 3 && min(n, m) > 4 {
					continue
				}
			case useRef && s.refs[pt.Line] != "":
				if c.sim < 0.85 || k < 5 {
					continue // another number: only if it stops in the same places
				}
			case c.sim < 0.6 || k < 3 && group == "road":
				continue
			}
		}
		c.score = c.sim + 0.03*float64(pt.Share)
		if l.sameRef {
			c.score += 0.5
		}
		if op := s.Data.Lines[pt.Line].Operator; op != "" && q.operator != "" && textx.SameName(op, q.operator) {
			c.score += 0.05
		}
		if best == nil || c.score > best.score+1e-9 {
			best = c
		}
	}
	return best
}

func (s *Source) stopsOf(p *feeds.Pattern) []place {
	out := make([]place, len(p.Stops))
	for i, x := range p.Stops {
		st := &s.Data.Stops[x]
		out[i] = place{Point: st.Point, name: st.Name}
		if st.Code != "" {
			out[i].codes = []string{st.Code}
		}
	}
	return out
}

// moved is how far a stop with the same name can be.
const moved = 300

// align finds the pairs of stops, in the same order in both lists, that agree best.
func align(a, b []place, radius float64) []pair {
	n, m := len(a), len(b)
	best := make([]float64, (n+1)*(m+1))
	gain := make([]float64, n*m)
	at := func(i, j int) *float64 { return &best[i*(m+1)+j] }
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			v := max(*at(i-1, j), *at(i, j-1))
			d := geo.Dist(a[i-1].Point, b[j-1].Point)
			if d <= max(radius, moved) {
				same := a[i-1].name != "" && b[j-1].name != "" && textx.SameName(a[i-1].name, b[j-1].name)
				g := 1 - 0.5*d/radius
				if d > radius {
					if !same {
						*at(i, j) = v
						continue
					}
					g = 0.2 // the same stop, drawn elsewhere or moved
				} else if same {
					g += 0.1
				}
				for _, c := range a[i-1].codes {
					if slices.Contains(b[j-1].codes, c) {
						g += 0.3
					}
				}
				gain[(i-1)*m+j-1] = g
				v = max(v, *at(i-1, j-1)+g)
			}
			*at(i, j) = v
		}
	}
	var out []pair
	for i, j := n, m; i > 0 && j > 0; {
		g := gain[(i-1)*m+j-1]
		v := *at(i, j)
		switch {
		case g > 0 && math.Abs(v-*at(i-1, j-1)-g) < 1e-9:
			out = append(out, pair{i - 1, j - 1, geo.Dist(a[i-1].Point, b[j-1].Point)})
			i--
			j--
		case v == *at(i-1, j):
			i--
		default:
			j--
		}
	}
	slices.Reverse(out)
	return out
}
