package feeds

import (
	"archive/zip"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/giopera/transit-viewer/backend/internal/geo"
)

// horizon is how far ahead trips are counted: a sequence of stops used only by
// trips that are over, or far in the future, says nothing about OSM today.
const horizon = 60

// table reads a file of the archive row by row; get returns a column of the row
// ("" when the file does not have it). A missing file has no rows.
func table(z *zip.Reader, name string, row func(get func(col string) string)) error {
	f, err := z.Open(name)
	if err != nil {
		return nil // optional; the caller notices when nothing is left
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.ReuseRecord, r.FieldsPerRecord, r.LazyQuotes = true, -1, true
	head, err := r.Read()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	cols := map[string]int{}
	for i, h := range head {
		cols[strings.TrimSpace(strings.Trim(strings.TrimPrefix(h, "\ufeff"), `"`))] = i
	}
	var rec []string
	get := func(col string) string {
		if i, ok := cols[col]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	for {
		rec, err = r.Read()
		if err == io.EOF {
			return nil
		}
		var pe *csv.ParseError
		if errors.As(err, &pe) {
			continue // a broken line does not spoil the rest
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		row(get)
	}
}

// activeDays counts the days each service runs from today on, within horizon.
func activeDays(z *zip.Reader, today time.Time) (map[string]int, error) {
	const layout = "20060102"
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	end := today.AddDate(0, 0, horizon)
	days := map[string]map[int]bool{}
	of := func(id string) map[int]bool {
		if days[id] == nil {
			days[id] = map[int]bool{}
		}
		return days[id]
	}
	week := []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}
	err := table(z, "calendar.txt", func(get func(string) string) {
		from, err1 := time.Parse(layout, get("start_date"))
		to, err2 := time.Parse(layout, get("end_date"))
		if err1 != nil || err2 != nil {
			return
		}
		set := of(strings.Clone(get("service_id")))
		var on [7]bool
		for i, d := range week {
			on[i] = get(d) == "1"
		}
		for i := range horizon {
			d := today.AddDate(0, 0, i)
			if !d.Before(from) && !d.After(to) && on[d.Weekday()] {
				set[i] = true
			}
		}
	})
	if err != nil {
		return nil, err
	}
	err = table(z, "calendar_dates.txt", func(get func(string) string) {
		d, err := time.Parse(layout, get("date"))
		if err != nil {
			return
		}
		set := of(strings.Clone(get("service_id")))
		if d.Before(today) || !d.Before(end) {
			return
		}
		i := int(d.Sub(today).Hours() / 24)
		if get("exception_type") == "2" {
			delete(set, i)
		} else {
			set[i] = true
		}
	})
	n := map[string]int{}
	for id, set := range days {
		n[id] = len(set)
	}
	return n, err
}

// gtfsMode is the OSM route=* of a route_type, basic or extended.
func gtfsMode(t string) string {
	n, err := strconv.Atoi(t)
	if err != nil {
		return ""
	}
	switch {
	case n == 0 || n == 5 || (n >= 900 && n < 1000):
		return "tram"
	case n == 1 || (n >= 400 && n < 500):
		return "subway"
	case n == 2 || (n >= 100 && n < 200):
		return "train"
	case n == 3 || (n >= 200 && n < 300) || (n >= 700 && n < 800):
		return "bus"
	case n == 4 || (n >= 1000 && n < 1100) || n == 1200:
		return "ferry"
	case n == 7 || (n >= 1400 && n < 1500):
		return "funicular"
	case n == 11 || n == 800:
		return "trolleybus"
	case n == 12:
		return "monorail"
	}
	return "" // lifts, taxis, planes
}

// ReadGTFS reads a GTFS archive.
func ReadGTFS(z *zip.Reader, cfg *Feed, today time.Time) (*Data, error) {
	b := newBuilder()
	agencies := map[string]string{}
	if err := table(z, "agency.txt", func(get func(string) string) {
		agencies[strings.Clone(get("agency_id"))] = strings.Clone(get("agency_name"))
	}); err != nil {
		return nil, err
	}
	if err := table(z, "stops.txt", func(get func(string) string) {
		if t := get("location_type"); t != "" && t != "0" {
			return
		}
		lat, err1 := strconv.ParseFloat(get("stop_lat"), 64)
		lon, err2 := strconv.ParseFloat(get("stop_lon"), 64)
		if err1 != nil || err2 != nil {
			return
		}
		name := get("stop_name")
		if cfg.NameColumn != "" {
			if v := get(cfg.NameColumn); v != "" {
				name = v
			}
		}
		b.stops[strings.Clone(get("stop_id"))] = &Stop{Code: strings.Clone(get("stop_code")), Name: strings.Clone(name), Point: geo.Point{Lon: lon, Lat: lat}}
	}); err != nil {
		return nil, err
	}
	if err := table(z, "routes.txt", func(get func(string) string) {
		op := agencies[get("agency_id")]
		if op == "" && len(agencies) == 1 {
			for _, v := range agencies {
				op = v
			}
		}
		b.lines[strings.Clone(get("route_id"))] = &Line{Ref: cfg.ref(strings.Clone(get("route_short_name"))), Name: strings.Clone(get("route_long_name")),
			Mode: gtfsMode(get("route_type")), Colour: colour(get("route_color")), Operator: op}
	}); err != nil {
		return nil, err
	}
	days, err := activeDays(z, today)
	if err != nil {
		return nil, err
	}

	type trip struct {
		id, route, headsign, shape string
		days                       int
	}
	var trips []trip
	tripAt := map[string]int32{}
	if err := table(z, "trips.txt", func(get func(string) string) {
		t := trip{strings.Clone(get("trip_id")), strings.Clone(get("route_id")), strings.Clone(get("trip_headsign")), strings.Clone(get("shape_id")), days[get("service_id")]}
		tripAt[t.id] = int32(len(trips))
		trips = append(trips, t)
	}); err != nil {
		return nil, err
	}

	// Millions of rows: ids become numbers, and the rows are sorted by trip and
	// sequence only when the file is not in order already.
	type call struct{ trip, seq, stop int32 }
	var calls []call
	stopIDs, stopAt := []string{}, map[string]int32{}
	sorted := true
	lastTrip, lastAt := "", int32(-1)
	if err := table(z, "stop_times.txt", func(get func(string) string) {
		if id := get("trip_id"); id != lastTrip {
			lastTrip = strings.Clone(id)
			at, ok := tripAt[id]
			if !ok {
				at = -1
			}
			lastAt = at
		}
		if lastAt < 0 {
			return
		}
		sid := get("stop_id")
		si, ok := stopAt[sid]
		if !ok {
			sid = strings.Clone(sid)
			si = int32(len(stopIDs))
			stopAt[sid] = si
			stopIDs = append(stopIDs, sid)
		}
		seq, _ := strconv.Atoi(get("stop_sequence"))
		c := call{lastAt, int32(seq), si}
		if n := len(calls); n > 0 && (calls[n-1].trip > c.trip || (calls[n-1].trip == c.trip && calls[n-1].seq > c.seq)) {
			sorted = false
		}
		calls = append(calls, c)
	}); err != nil {
		return nil, err
	}
	if !sorted {
		slices.SortFunc(calls, func(a, b call) int {
			if a.trip != b.trip {
				return int(a.trip) - int(b.trip)
			}
			return int(a.seq) - int(b.seq)
		})
	}
	for i := 0; i < len(calls); {
		j := i
		for j < len(calls) && calls[j].trip == calls[i].trip {
			j++
		}
		stops := make([]string, j-i)
		for k := range stops {
			stops[k] = stopIDs[calls[i+k].stop]
		}
		t := trips[calls[i].trip]
		b.add(t.route, stops, t.days, t.headsign, t.shape, t.id)
		i = j
	}

	if cfg.Trust.Shapes {
		used := map[string]bool{}
		for _, p := range b.drafts {
			used[p.shapeID] = true
		}
		type pt struct {
			seq int
			p   geo.Point
		}
		pts := map[string][]pt{}
		if err := table(z, "shapes.txt", func(get func(string) string) {
			id := get("shape_id")
			if !used[id] {
				return
			}
			lat, err1 := strconv.ParseFloat(get("shape_pt_lat"), 64)
			lon, err2 := strconv.ParseFloat(get("shape_pt_lon"), 64)
			seq, err3 := strconv.Atoi(get("shape_pt_sequence"))
			if err1 != nil || err2 != nil || err3 != nil {
				return
			}
			if _, ok := pts[id]; !ok {
				id = strings.Clone(id)
			}
			pts[id] = append(pts[id], pt{seq, geo.Point{Lon: lon, Lat: lat}})
		}); err != nil {
			return nil, err
		}
		for id, l := range pts {
			slices.SortStableFunc(l, func(a, b pt) int { return a.seq - b.seq })
			line := make([]geo.Point, len(l))
			for i, x := range l {
				line[i] = x.p
			}
			b.shapes[id] = geo.Simplify(line, 8)
		}
	}
	d := b.build(cfg)
	if len(d.Patterns) == 0 {
		return nil, fmt.Errorf("no usable trip in the archive (%d routes, %d stops, %d trips)", len(b.lines), len(b.stops), len(trips))
	}
	return d, nil
}
