// Package compare matches the OSM public transport relations with the lines of
// the timetable feeds, and lists how they differ. A difference is reported only
// on the parts of a feed whose trust flag is set.
package compare

import (
	"cmp"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/giopera/transit-viewer/backend/internal/check"
	"github.com/giopera/transit-viewer/backend/internal/feeds"
	"github.com/giopera/transit-viewer/backend/internal/geo"
	"github.com/giopera/transit-viewer/backend/internal/osm"
	"github.com/giopera/transit-viewer/backend/internal/textx"
)

// Outcomes of the comparison.
const (
	Same     = "same"      // the line of the operator, without differences worth a warning
	Differs  = "differs"   // the line of the operator, with differences
	OSMOnly  = "osm_only"  // the operator's feed is complete and does not have it
	FeedOnly = "feed_only" // a line that OSM does not have
	NoData   = "no_data"   // no feed to compare with
)

// Row is a relation, or a line that OSM does not have.
type Row struct {
	ID       string
	Relation *osm.Relation // nil for feed_only
	Report   *check.Report
	Mode     string
	Match    string
	Health   string
	Ref      string
	Name     string
	Operator string
	Feed     string
	Point    geo.Point
	Lines    [][]geo.Point
	Issues   []check.Issue
	Stops    []StopRow
	Line     *LineInfo
}

// StopRow is one stop of the comparison: on OSM, in the feed or in both.
type StopRow struct {
	State  string      `json:"s"` // ok, missing (not in the relation), extra (not in the feed), none (not compared)
	Object string      `json:"o,omitempty"`
	Name   string      `json:"n,omitempty"`
	Ref    string      `json:"r,omitempty"`
	At     *[2]float64 `json:"at,omitempty"`
	Feed   string      `json:"fn,omitempty"` // name in the feed
	FeedAt *[2]float64 `json:"fat,omitempty"`
	Dist   int         `json:"d,omitempty"`
}

// LineInfo describes the line of the feed that was matched.
type LineInfo struct {
	Feed       string  `json:"feed"`
	Ref        string  `json:"ref,omitempty"`
	Name       string  `json:"name,omitempty"`
	Operator   string  `json:"operator,omitempty"`
	Colour     string  `json:"colour,omitempty"`
	Headsign   string  `json:"headsign,omitempty"`
	Stops      int     `json:"stops"`
	Trips      int32   `json:"trips"`
	Share      float64 `json:"share"`    // of the trips of the line that follow this sequence
	Similarity float64 `json:"sim"`      // share of the stops that agree
	Variants   int     `json:"variants"` // sequences of the line
}

// Input of a run.
type Input struct {
	OSM     *osm.Data
	Sources []*Source
}

// Result of a run.
type Result struct {
	Rows   []*Row
	Audits map[string]*Audit
}

type work struct {
	row  *Row
	seq  []check.Stop
	cand *candidate
}

// Run compares everything.
func Run(in Input) *Result {
	works := make([]*work, len(in.OSM.Routes))
	parallel(len(works), func(i int) {
		r := in.OSM.Routes[i]
		rep := check.Route(in.OSM, r)
		w := &work{row: &Row{ID: fmt.Sprintf("r%d", r.ID), Relation: r, Report: rep, Mode: r.Mode(), Ref: r.Ref(),
			Name: r.Tags["name"], Operator: cmp.Or(r.Tags["operator"], r.Tags["network"]), Issues: rep.Issues, Point: middle(rep, r.Point), Lines: rep.Path}, seq: rep.Sequence()}
		w.cand = findBest(in.Sources, routeQuery(r, rep, w.seq), nil)
		works[i] = w
	})
	res := &Result{Audits: audits(in.Sources, works)}
	covered := map[*Source]map[int32]bool{} // patterns that a relation follows
	matched := map[*Source]map[int32]bool{} // lines
	for _, s := range in.Sources {
		covered[s], matched[s] = map[int32]bool{}, map[int32]bool{}
	}
	for _, w := range works {
		if c := w.cand; c != nil {
			covered[c.src][c.pattern] = true
			matched[c.src][c.src.Data.Patterns[c.pattern].Line] = true
		}
	}
	known := coverage(works)
	parallel(len(works), func(i int) {
		w := works[i]
		if w.cand == nil {
			w.noMatch(known)
		} else {
			w.differences(res.Audits[w.cand.src.Feed.ID], covered[w.cand.src])
		}
		w.row.Health = check.Health(w.row.Issues)
	})
	for _, w := range works {
		res.Rows = append(res.Rows, w.row)
	}
	res.Rows = append(res.Rows, feedOnly(in, matched, res.Audits)...)
	return res
}

func parallel(n int, f func(int)) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				f(i)
			}
		}()
	}
	wg.Wait()
}

// middle is where the relation is shown as a point: on its path, halfway, or
// else at one of its stops. The centre of its area can be far from both.
func middle(rep *check.Report, centre geo.Point) geo.Point {
	total := 0.0
	for _, l := range rep.Path {
		total += geo.Length(l)
	}
	left := total / 2
	for _, l := range rep.Path {
		for i := 1; i < len(l); i++ {
			d := geo.Dist(l[i-1], l[i])
			if d > 0 && d >= left {
				t := left / d
				return geo.Point{Lon: l[i-1].Lon + t*(l[i].Lon-l[i-1].Lon), Lat: l[i-1].Lat + t*(l[i].Lat-l[i-1].Lat)}
			}
			left -= d
		}
	}
	if n := len(rep.Stops); n > 0 {
		return rep.Stops[n/2].Point
	}
	return centre
}

func routeQuery(r *osm.Relation, rep *check.Report, seq []check.Stop) *query {
	q := &query{mode: r.Mode(), ref: r.Ref(), operator: r.Tags["operator"], any: rep.OldWay}
	for _, s := range seq {
		q.stops = append(q.stops, place{s.Point, s.Name, s.Codes})
	}
	if len(q.stops) < 2 {
		for _, l := range rep.Path {
			q.path = append(q.path, along(l, 80)...)
		}
	}
	return q
}

// along returns points of a line not more than step metres apart.
func along(l []geo.Point, step float64) []geo.Point {
	var out []geo.Point
	for i := 1; i < len(l); i++ {
		n := math.Ceil(geo.Dist(l[i-1], l[i]) / step)
		for k := 0.0; k < n; k++ {
			out = append(out, geo.Point{Lon: l[i-1].Lon + (l[i].Lon-l[i-1].Lon)*k/n, Lat: l[i-1].Lat + (l[i].Lat-l[i-1].Lat)*k/n})
		}
	}
	return out
}

func findBest(sources []*Source, q *query, skip *Source) *candidate {
	if len(q.stops) < 2 && len(q.path) == 0 {
		return nil
	}
	area := newBox()
	for _, p := range q.stops {
		area.add(p.Point)
	}
	for _, p := range q.path {
		area.add(p)
	}
	var best *candidate
	for _, s := range sources {
		if s == skip || !s.box.near(area) {
			continue
		}
		if c := s.find(q); c != nil && (best == nil || c.score > best.score+1e-9) {
			best = c
		}
	}
	return best
}

// coverage learns which operators and networks, as written on OSM, belong to
// which feed: those whose relations are mostly found in it.
func coverage(works []*work) map[string]*Source {
	total := map[string]int{}
	found := map[string]map[*Source]int{}
	for _, w := range works {
		for _, k := range owners(w.row.Relation) {
			total[k]++
			if w.cand != nil {
				if found[k] == nil {
					found[k] = map[*Source]int{}
				}
				found[k][w.cand.src]++
			}
		}
	}
	out := map[string]*Source{}
	for k, m := range found {
		for s, n := range m {
			if s.Feed.Trust.Complete && s.Feed.Trust.LineRefs && n >= 3 && float64(n) >= 0.6*float64(total[k]) {
				out[k] = s
			}
		}
	}
	return out
}

func owners(r *osm.Relation) (out []string) {
	for _, k := range []string{"operator", "network"} {
		if v := textx.Fold(strings.TrimSpace(r.Tags[k])); v != "" {
			out = append(out, osm.Group(r.Mode())+"|"+k+"|"+v)
		}
	}
	return
}

func (w *work) noMatch(known map[string]*Source) {
	w.row.Match = NoData
	for _, s := range w.seq {
		w.row.Stops = append(w.row.Stops, osmStop(&s, "none"))
	}
	if w.row.Ref == "" || w.row.Report.Partial || len(w.seq) < 2 {
		return
	}
	for _, k := range owners(w.row.Relation) {
		if s := known[k]; s != nil {
			w.row.Match, w.row.Feed = OSMOnly, s.Feed.ID
			w.row.Issues = append(w.row.Issues, check.Issue{Code: "not_in_feed", Level: check.Warning})
			return
		}
	}
}

func coord(p geo.Point) *[2]float64 { return &[2]float64{geo.Round(p.Lon), geo.Round(p.Lat)} }

func osmStop(s *check.Stop, state string) StopRow {
	return StopRow{State: state, Object: s.Object(), Name: s.Name, Ref: s.Ref, At: coord(s.Point)}
}

func sameOperator(v string, l *feeds.Line, f *feeds.Feed) bool {
	return textx.SameCompany(v, l.Operator) || textx.SameCompany(v, f.Name)
}

// differences lists what does not agree with the feed.
func (w *work) differences(a *Audit, covered map[int32]bool) {
	c, row, rel := w.cand, w.row, w.row.Relation
	d := c.src.Data
	pt := &d.Patterns[c.pattern]
	line := c.line()
	trust := a.Used
	siblings := c.src.lines[pt.Line]
	row.Feed = c.src.Feed.ID
	row.Line = &LineInfo{Feed: row.Feed, Ref: line.Ref, Name: line.Name, Operator: line.Operator, Colour: line.Colour, Headsign: pt.Headsign,
		Stops: len(pt.Stops), Trips: pt.Trips, Share: round2(float64(pt.Share)), Similarity: round2(c.sim), Variants: len(siblings)}
	if !trust.Colours {
		row.Line.Colour = ""
	}
	if !trust.Headsigns {
		row.Line.Headsign = ""
	}
	add := func(i check.Issue) { row.Issues = append(row.Issues, i) }

	w.compareStops(c, trust, siblings, add)

	if trust.LineRefs && row.Ref != "" && line.Ref != "" && textx.Ref(row.Ref) != textx.Ref(line.Ref) {
		is := check.Issue{Code: "ref_differs", Level: check.Warning, OSM: row.Ref, Other: line.Ref}
		if textx.RefBase(row.Ref) == textx.RefBase(line.Ref) || osm.Group(row.Mode) != "road" {
			is.Code, is.Level = "ref_variant", check.Info // 43A is a variant of 43; metros and funiculars have codes of their own
		}
		add(is)
	}
	if v := rel.Tags["colour"]; trust.Colours && v != "" && line.Colour != "" && !sameColour(v, line.Colour) {
		add(check.Issue{Code: "colour_differs", Level: check.Info, OSM: v, Other: line.Colour})
	}
	if v := rel.Tags["operator"]; trust.Operators && v != "" && line.Operator != "" && !sameOperator(v, line, c.src.Feed) {
		add(check.Issue{Code: "operator_differs", Level: check.Info, OSM: v, Other: line.Operator})
	}
	if v := rel.Tags["to"]; !row.Report.OldWay && v != "" && trust.Headsigns && pt.Headsign != "" &&
		!textx.SameName(v, pt.Headsign) && !textx.SameName(v, d.Stops[pt.Stops[len(pt.Stops)-1]].Name) {
		add(check.Issue{Code: "to_differs", Level: check.Info, OSM: v, Other: pt.Headsign})
	}
	if v := rel.Tags["gtfs:route_id"]; trust.IDs && v != "" && !slices.Contains(line.IDs, v) {
		add(check.Issue{Code: "gtfs_stale", Level: check.Info, OSM: v, Other: strings.Join(line.IDs, ";")})
	}
	if trust.Shapes && len(pt.Shape) > 1 && !row.Report.Partial && len(row.Report.Path) > 0 && !row.Report.OldWay {
		is := check.Issue{Code: "path_differs", Level: check.Warning}
		pts := along(pt.Shape, 100)
		for _, p := range pts {
			best := math.Inf(1)
			for _, l := range row.Report.Path {
				if best = min(best, geo.ToLine(p, l)); best < 60 {
					break
				}
			}
			if best >= 60 {
				is.Place(p, "")
			}
		}
		if len(pts) > 0 && float64(is.Count) > max(3, 0.08*float64(len(pts))) {
			is.Count = is.Count * 100 / len(pts) // percent
			add(is)
		}
	}
	missing := 0
	for _, p := range siblings {
		if x := &d.Patterns[p]; !covered[p] && x.Share >= 0.2 && !w.similar(c.src, x, siblings, covered) {
			missing++
		}
	}
	if missing > 0 && trust.Sequences {
		add(check.Issue{Code: "variants_missing", Level: check.Info, Count: missing})
	}
	row.Match = Same
	for _, i := range row.Issues {
		switch i.Code {
		case "stops_missing", "stops_extra", "ref_differs", "path_differs":
			row.Match = Differs
		}
	}
}

// similar reports whether a relation follows a sequence of stops almost equal to x.
func (w *work) similar(s *Source, x *feeds.Pattern, siblings []int32, covered map[int32]bool) bool {
	set := map[int32]bool{}
	for _, v := range x.Stops {
		set[v] = true
	}
	for _, p := range siblings {
		if !covered[p] {
			continue
		}
		n := 0
		o := s.Data.Patterns[p].Stops
		for _, v := range o {
			if set[v] {
				n++
			}
		}
		if 2*float64(n) >= 0.8*float64(len(o)+len(x.Stops)) {
			return true
		}
	}
	return false
}

func (w *work) compareStops(c *candidate, trust feeds.Trust, siblings []int32, add func(check.Issue)) {
	d, row := c.src.Data, w.row
	pt := &d.Patterns[c.pattern]
	if len(w.seq) < 2 { // matched along the path: nothing to compare, but show the stops
		for _, x := range pt.Stops {
			s := &d.Stops[x]
			row.Stops = append(row.Stops, StopRow{State: "missing", Feed: s.Name, FeedAt: coord(s.Point)})
		}
		return
	}
	radius := c.src.radius(row.Mode)
	missing := check.Issue{Code: "stops_missing", Level: check.Warning}
	extra := check.Issue{Code: "stops_extra", Level: check.Warning}
	far := check.Issue{Code: "stop_moved", Level: check.Info}
	names := check.Issue{Code: "stop_names", Level: check.Info}
	codes := check.Issue{Code: "stop_codes", Level: check.Info}
	// With both directions in one relation, a stop is right if any trip of the line uses it.
	elsewhere := func(p geo.Point) bool {
		for _, q := range siblings {
			for _, x := range d.Patterns[q].Stops {
				if geo.Dist(p, d.Stops[x].Point) <= radius {
					return true
				}
			}
		}
		return false
	}
	onOSM := func(p geo.Point) bool {
		for i := range w.seq {
			if geo.Dist(p, w.seq[i].Point) <= radius {
				return true
			}
		}
		return false
	}
	any := row.Report.OldWay
	i, j := 0, 0
	flush := func(a, b int) {
		for ; j < b; j++ {
			s := &d.Stops[pt.Stops[j]]
			if any && onOSM(s.Point) {
				continue
			}
			row.Stops = append(row.Stops, StopRow{State: "missing", Feed: s.Name, FeedAt: coord(s.Point)})
			missing.Place(s.Point, "")
		}
		for ; i < a; i++ {
			s := &w.seq[i]
			if any && elsewhere(s.Point) {
				row.Stops = append(row.Stops, osmStop(s, "ok"))
				continue
			}
			row.Stops = append(row.Stops, osmStop(s, "extra"))
			extra.Place(s.Point, s.Object())
		}
	}
	for _, p := range c.pairs {
		flush(p.a, p.b)
		s, f := &w.seq[p.a], &d.Stops[pt.Stops[p.b]]
		r := osmStop(s, "ok")
		r.Feed, r.FeedAt, r.Dist = f.Name, coord(f.Point), int(math.Round(p.dist))
		row.Stops = append(row.Stops, r)
		if p.dist > radius && trust.Positions {
			far.Place(s.Point, s.Object())
		}
		if trust.StopNames && !textx.SameName(s.Name, f.Name) {
			names.Place(s.Point, s.Object())
		}
		if trust.StopCodes && f.Code != "" && len(s.Codes) > 0 && !slices.ContainsFunc(s.Codes, func(v string) bool { return textx.Ref(v) == textx.Ref(f.Code) }) {
			codes.Place(s.Point, s.Object())
		}
		i, j = p.a+1, p.b+1
	}
	flush(len(w.seq), len(pt.Stops))
	if !trust.Sequences || row.Report.Partial {
		return
	}
	for _, x := range []check.Issue{missing, extra, far} {
		if x.Count > 0 {
			add(x)
		}
	}
	// A stop here and there with another name is news; most of them, a different habit.
	for _, x := range []check.Issue{names, codes} {
		if x.Count > 0 && (x.Count <= 2 || float64(x.Count) <= 0.5*float64(len(c.pairs))) {
			add(x)
		}
	}
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// feedOnly returns the lines that no relation follows.
func feedOnly(in Input, matched map[*Source]map[int32]bool, audits map[string]*Audit) []*Row {
	type job struct {
		s    *Source
		line int32
	}
	var jobs []job
	order := map[*Source]int{}
	for n, s := range in.Sources {
		order[s] = n
		if !s.Feed.Trust.LineRefs && s.Feed.Trust.LineNames == false {
			continue // numbers of trains, not lines
		}
		for l := range s.Data.Lines {
			if !matched[s][int32(l)] && len(s.lines[l]) > 0 {
				jobs = append(jobs, job{s, int32(l)})
			}
		}
	}
	out := make([]*Row, len(jobs))
	parallel(len(jobs), func(i int) {
		s, l := jobs[i].s, &jobs[i].s.Data.Lines[jobs[i].line]
		pt := &s.Data.Patterns[s.lines[jobs[i].line][0]]
		// The same line can be in two feeds, of the company and of the region.
		q := &query{mode: l.Mode, ref: l.Ref, operator: l.Operator, stops: s.stopsOf(pt)}
		if c := findBest(in.Sources, q, s); c != nil && c.sim >= 0.6 {
			other := c.src.Data.Patterns[c.pattern].Line
			if matched[c.src][other] || order[c.src] < order[s] {
				return
			}
		}
		row := &Row{ID: "f:" + s.Feed.ID + ":" + l.ID(), Mode: l.Mode, Match: FeedOnly, Health: "none", Ref: l.Ref, Name: l.Name, Operator: l.Operator, Feed: s.Feed.ID,
			Line: &LineInfo{Feed: s.Feed.ID, Ref: l.Ref, Name: l.Name, Operator: l.Operator, Stops: len(pt.Stops), Trips: pt.Trips, Share: round2(float64(pt.Share)), Variants: len(s.lines[jobs[i].line])}}
		var line []geo.Point
		for _, x := range pt.Stops {
			st := &s.Data.Stops[x]
			line = append(line, st.Point)
			row.Stops = append(row.Stops, StopRow{State: "missing", Feed: st.Name, FeedAt: coord(st.Point)})
		}
		row.Point = line[len(line)/2]
		row.Lines = [][]geo.Point{line}
		out[i] = row
	})
	rows := slices.DeleteFunc(out, func(r *Row) bool { return r == nil })
	for _, r := range rows {
		audits[r.Feed].FeedOnly++
	}
	return rows
}
