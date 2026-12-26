package compare

import (
	"slices"
	"strconv"
	"strings"

	"github.com/giopera/transit-viewer/backend/internal/feeds"
	"github.com/giopera/transit-viewer/backend/internal/osm"
	"github.com/giopera/transit-viewer/backend/internal/textx"
)

// Audit measures how a feed agrees with OSM on the lines found in both. It
// helps to set the trust flags, and switches off by itself the ones that are
// plainly wrong: if most of the values disagree, the feed (or OSM) means
// something else and a warning on each stop would say nothing.
type Audit struct {
	Relations int         `json:"relations"` // matched
	Lines     int         `json:"lines"`     // with at least one relation
	FeedOnly  int         `json:"feed_only"`
	Distance  int         `json:"distance"` // median distance of the stops, metres
	Stops     Rate        `json:"stops"`    // stops of the feed found in the relation
	Names     Rate        `json:"stop_names"`
	Codes     Rate        `json:"stop_codes"`
	Refs      Rate        `json:"line_refs"`
	Colours   Rate        `json:"colours"`
	Operators Rate        `json:"operators"`
	Used      feeds.Trust `json:"used"`          // the flags after the check
	Off       []string    `json:"off,omitempty"` // flags switched off here
}

// Rate is how many values agree among those compared.
type Rate struct {
	OK    int `json:"ok"`
	Total int `json:"total"`
}

func (r *Rate) count(ok bool) {
	r.Total++
	if ok {
		r.OK++
	}
}

func (r Rate) mostlyWrong() bool { return r.Total >= 30 && r.OK*2 < r.Total }

func audits(sources []*Source, works []*work) map[string]*Audit {
	out := map[string]*Audit{}
	dist := map[string][]float64{}
	lines := map[string]map[int32]bool{}
	for _, s := range sources {
		out[s.Feed.ID] = &Audit{Used: s.Feed.Trust}
		lines[s.Feed.ID] = map[int32]bool{}
	}
	for _, w := range works {
		c := w.cand
		if c == nil {
			continue
		}
		id := c.src.Feed.ID
		a, d := out[id], c.src.Data
		pt := &d.Patterns[c.pattern]
		a.Relations++
		lines[id][pt.Line] = true
		l := c.line()
		if w.row.Ref != "" && l.Ref != "" {
			a.Refs.count(textx.Ref(w.row.Ref) == textx.Ref(l.Ref) || textx.RefBase(w.row.Ref) == textx.RefBase(l.Ref))
		}
		if v := w.row.Relation.Tags["colour"]; v != "" && l.Colour != "" {
			a.Colours.count(sameColour(v, l.Colour))
		}
		if v := w.row.Relation.Tags["operator"]; v != "" && l.Operator != "" {
			a.Operators.count(sameOperator(v, l, c.src.Feed))
		}
		if len(w.seq) < 2 {
			continue
		}
		a.Stops.OK += len(c.pairs)
		a.Stops.Total += len(pt.Stops)
		for _, p := range c.pairs {
			s, f := &w.seq[p.a], &d.Stops[pt.Stops[p.b]]
			if osm.Group(w.row.Mode) == "road" {
				dist[id] = append(dist[id], p.dist)
			}
			if s.Name != "" && f.Name != "" {
				a.Names.count(textx.SameName(s.Name, f.Name))
			}
			if len(s.Codes) > 0 && f.Code != "" {
				a.Codes.count(slices.ContainsFunc(s.Codes, func(v string) bool { return textx.Ref(v) == textx.Ref(f.Code) }))
			}
		}
	}
	for id, a := range out {
		a.Lines = len(lines[id])
		if x := dist[id]; len(x) > 0 {
			slices.Sort(x)
			a.Distance = int(x[len(x)/2])
		}
		off := func(flag *bool, name string, r Rate) {
			if *flag && r.mostlyWrong() {
				*flag = false
				a.Off = append(a.Off, name)
			}
		}
		off(&a.Used.StopNames, "stop_names", a.Names)
		off(&a.Used.StopCodes, "stop_codes", a.Codes)
		off(&a.Used.Operators, "operators", a.Operators)
		off(&a.Used.Colours, "colours", a.Colours)
	}
	return out
}

// sameColour allows small differences: the same red is written in many ways.
func sameColour(a, b string) bool {
	x, ok1 := rgb(a)
	y, ok2 := rgb(b)
	if !ok1 || !ok2 {
		return true // a name: not worth a report
	}
	d := 0
	for i := range x {
		d += (x[i] - y[i]) * (x[i] - y[i])
	}
	return d < 60*60
}

func rgb(s string) (c [3]int, ok bool) {
	s = strings.TrimPrefix(s, "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	n, err := strconv.ParseUint(s, 16, 32)
	if err != nil || len(s) != 6 {
		return c, false
	}
	return [3]int{int(n >> 16), int(n >> 8 & 255), int(n & 255)}, true
}
