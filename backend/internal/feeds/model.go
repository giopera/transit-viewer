// Package feeds reads the timetables of the operators, in GTFS or NeTEx, and
// reduces them to what can be compared with OSM: lines, the sequences of stops
// they serve and the stops.
package feeds

import (
	"cmp"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/giopera/transit-viewer/backend/internal/geo"
)

// Data is one feed.
type Data struct {
	Stops    []Stop
	Lines    []Line
	Patterns []Pattern
	Version  string
	Problems []Problem
}

// Stop is a place where vehicles stop.
type Stop struct {
	ID, Code, Name string
	geo.Point
}

// Line is what passengers know under one number.
type Line struct {
	IDs      []string // route_id or Line id; several when the feed splits a line
	Ref      string
	Name     string
	Mode     string // an OSM value of route=*
	Colour   string // #RRGGBB
	Operator string
}

// ID is the first identifier of the line.
func (l *Line) ID() string { return l.IDs[0] }

// Pattern is a sequence of stops that some trips of a line follow.
type Pattern struct {
	Line     int32
	Headsign string
	Stops    []int32
	Trips    int32 // trips in the coming weeks, or in the whole feed when it does not say
	Share    float32
	Shape    []geo.Point
	ShapeID  string
	TripID   string // one of the trips
}

// Problem is something wrong inside a feed.
type Problem struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
	Note  string `json:"note,omitempty"`
}

// Stats summarises a feed.
type Stats struct {
	Lines    int            `json:"lines"`
	Patterns int            `json:"patterns"`
	Stops    int            `json:"stops"`
	Modes    map[string]int `json:"modes"`
}

func (d *Data) Stats() Stats {
	s := Stats{Lines: len(d.Lines), Patterns: len(d.Patterns), Stops: len(d.Stops), Modes: map[string]int{}}
	for _, l := range d.Lines {
		s.Modes[l.Mode]++
	}
	return s
}

func (d *Data) problem(code string, count int, note string) {
	if count > 0 {
		d.Problems = append(d.Problems, Problem{code, count, note})
	}
}

// draft is a pattern as the readers collect it.
type draft struct {
	line                      string
	headsign, shapeID, tripID string
	stops                     []string
	trips                     int
}

// builder joins what the two readers find into a Data.
type builder struct {
	stops  map[string]*Stop
	lines  map[string]*Line
	drafts map[string]*draft
	shapes map[string][]geo.Point
}

func newBuilder() *builder {
	return &builder{stops: map[string]*Stop{}, lines: map[string]*Line{}, drafts: map[string]*draft{}, shapes: map[string][]geo.Point{}}
}

func seqKey(line string, stops []string) string {
	h := sha1.New()
	h.Write([]byte(line))
	for _, s := range stops {
		h.Write([]byte{0})
		h.Write([]byte(s))
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// add counts trips on a sequence of stops.
func (b *builder) add(line string, stops []string, trips int, headsign, shapeID, tripID string) {
	k := seqKey(line, stops)
	p := b.drafts[k]
	if p == nil {
		p = &draft{line: line, stops: stops, headsign: headsign, shapeID: shapeID, tripID: tripID}
		b.drafts[k] = p
	}
	p.trips += trips
}

// build makes the Data. Lines with the same number, operator and mode that
// pass near each other are one line: some feeds write one per direction or per season.
func (b *builder) build(cfg *Feed) *Data {
	d := &Data{}
	noTrips, badPos, short := 0, 0, 0
	active := false
	for _, p := range b.drafts {
		active = active || p.trips > 0
	}
	keys := make([]string, 0, len(b.drafts))
	for k := range b.drafts {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	stopAt := map[string]int32{}
	useStop := func(id string) (int32, bool) {
		if i, ok := stopAt[id]; ok {
			return i, i >= 0
		}
		s := b.stops[id]
		if s == nil || !inItaly(s.Point) {
			badPos++
			stopAt[id] = -1
			return 0, false
		}
		s.ID, s.Name, s.Code = id, strings.Join(strings.Fields(capture(cfg.nameRE, s.Name)), " "), capture(cfg.codeRE, s.Code)
		stopAt[id] = int32(len(d.Stops))
		d.Stops = append(d.Stops, *s)
		return stopAt[id], true
	}

	merged := map[string]int32{}
	lineOf := map[string]int32{}
	near := map[int32]map[geo.Cell]bool{} // where each line stops, with some room around
	for _, k := range keys {
		p := b.drafts[k]
		l := b.lines[p.line]
		if l == nil || l.Mode == "" {
			continue
		}
		if active && p.trips == 0 {
			noTrips++
			continue
		}
		var stops []int32
		for _, id := range p.stops {
			if i, ok := useStop(id); ok && (len(stops) == 0 || stops[len(stops)-1] != i) {
				stops = append(stops, i)
			}
		}
		if len(stops) < 2 {
			short++
			continue
		}
		key := strings.ToLower(l.Ref) + "\x00" + l.Mode + "\x00" + l.Operator
		if l.Ref == "" {
			key = "\x00" + p.line
		}
		li, ok := lineOf[p.line]
		if !ok {
			li, ok = merged[key]
		}
		for n := 2; ok; n++ { // a line with the same number elsewhere is another line
			shares := slices.Contains(d.Lines[li].IDs, p.line) || slices.ContainsFunc(stops, func(s int32) bool { return near[li][geo.CellOf(d.Stops[s].Point)] })
			if shares {
				break
			}
			key = fmt.Sprintf("%s\x00%d", strings.TrimRight(key, "\x00"), n)
			li, ok = merged[key]
		}
		if !ok {
			li = int32(len(d.Lines))
			merged[key] = li
			c := *l
			c.IDs = nil
			d.Lines = append(d.Lines, c)
			near[li] = map[geo.Cell]bool{}
		}
		if !slices.Contains(d.Lines[li].IDs, p.line) {
			d.Lines[li].IDs = append(d.Lines[li].IDs, p.line)
			lineOf[p.line] = li
		}
		for _, s := range stops {
			geo.Around(d.Stops[s].Point, func(c geo.Cell) { near[li][c] = true })
		}
		d.Patterns = append(d.Patterns, Pattern{Line: li, Headsign: p.headsign, Stops: stops, Trips: int32(p.trips),
			Shape: geo.Simplify(b.shapes[p.shapeID], 8), ShapeID: p.shapeID, TripID: p.tripID})
	}
	total := map[int32]int32{}
	for _, p := range d.Patterns {
		total[p.Line] += p.Trips
	}
	for i := range d.Patterns {
		if t := total[d.Patterns[i].Line]; t > 0 {
			d.Patterns[i].Share = float32(d.Patterns[i].Trips) / float32(t)
		}
	}
	slices.SortStableFunc(d.Patterns, func(a, b Pattern) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(b.Trips, a.Trips), cmp.Compare(len(b.Stops), len(a.Stops)))
	})
	for i := range d.Lines {
		slices.Sort(d.Lines[i].IDs)
	}
	if !active && len(d.Patterns) > 0 {
		d.problem("no_calendar", len(d.Patterns), "")
	}
	d.problem("expired_patterns", noTrips, "")
	d.problem("stops_without_position", badPos, "")
	d.problem("trips_too_short", short, "")
	noRef, noName := 0, 0
	for _, l := range d.Lines {
		if l.Ref == "" {
			noRef++
		}
	}
	at := map[[2]int32]int{}
	for _, s := range d.Stops {
		if s.Name == "" {
			noName++
		}
		at[[2]int32{int32(math.Round(s.Lon * 1e5)), int32(math.Round(s.Lat * 1e5))}]++
	}
	stacked := 0
	for _, n := range at {
		if n >= 3 {
			stacked += n
		}
	}
	d.problem("lines_without_number", noRef, "")
	d.problem("stops_without_name", noName, "")
	d.problem("stops_stacked", stacked, "")
	return d
}

// Hash identifies the content, to notice an update that changes nothing.
func (d *Data) Hash() string {
	h := sha1.New()
	for _, s := range d.Stops {
		fmt.Fprintf(h, "%s|%s|%s|%.6f|%.6f\n", s.ID, s.Code, s.Name, s.Lon, s.Lat)
	}
	for _, l := range d.Lines {
		fmt.Fprintf(h, "%v|%s|%s|%s|%s|%s\n", l.IDs, l.Ref, l.Name, l.Mode, l.Colour, l.Operator)
	}
	for _, p := range d.Patterns {
		binary.Write(h, binary.LittleEndian, p.Line)
		binary.Write(h, binary.LittleEndian, p.Stops)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func inItaly(p geo.Point) bool {
	return p.Lon > 5.5 && p.Lon < 19.5 && p.Lat > 34.5 && p.Lat < 48.5
}

func colour(s string) string {
	s = strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(s), "#"))
	if len(s) != 6 || strings.Trim(s, "0123456789ABCDEF") != "" {
		return ""
	}
	return "#" + s
}
