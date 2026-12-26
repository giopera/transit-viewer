package feeds

import (
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/giopera/transit-viewer/backend/internal/geo"
)

// NeTEx, Italian profile, level 1, as the regions publish it on the National
// Access Point: lines, stop points, journey patterns (the sequences of stops)
// and journeys. The files are up to 700 MB of XML, so they are read as a stream
// and the passing times, most of it, are skipped.

type nxRef struct {
	Ref string `xml:"ref,attr"`
}

type nxLine struct {
	ID         string `xml:"id,attr"`
	Name       string `xml:"Name"`
	ShortName  string `xml:"ShortName"`
	PublicCode string `xml:"PublicCode"`
	Mode       string `xml:"TransportMode"`
	Operator   nxRef  `xml:"OperatorRef"`
	Colour     string `xml:"Presentation>Colour"`
}

type nxStop struct {
	ID         string `xml:"id,attr"`
	Name       string `xml:"Name"`
	PublicCode string `xml:"PublicCode"`
	Lon        string `xml:"Location>Longitude"`
	Lat        string `xml:"Location>Latitude"`
	Pos        string `xml:"Location>pos"`
}

type nxPattern struct {
	ID       string `xml:"id,attr"`
	Name     string `xml:"Name"`
	Line     nxRef  `xml:"RouteView>LineRef"`
	Route    nxRef  `xml:"RouteRef"`
	Sequence struct {
		Points []struct {
			Order int   `xml:"order,attr"`
			Stop  nxRef `xml:"ScheduledStopPointRef"`
		} `xml:"StopPointInJourneyPattern"`
	} `xml:"pointsInSequence"`
}

func netexMode(m string) string {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "bus", "coach":
		return "bus"
	case "trolleybus":
		return "trolleybus"
	case "tram":
		return "tram"
	case "metro":
		return "subway"
	case "rail":
		return "train"
	case "water", "ferry":
		return "ferry"
	case "funicular":
		return "funicular"
	}
	return ""
}

func (s *nxStop) point() (geo.Point, bool) {
	lon, err1 := strconv.ParseFloat(strings.TrimSpace(s.Lon), 64)
	lat, err2 := strconv.ParseFloat(strings.TrimSpace(s.Lat), 64)
	if err1 != nil || err2 != nil {
		f := strings.Fields(s.Pos) // latitude first
		if len(f) < 2 {
			return geo.Point{}, false
		}
		lat, err1 = strconv.ParseFloat(f[0], 64)
		lon, err2 = strconv.ParseFloat(f[1], 64)
		if err1 != nil || err2 != nil {
			return geo.Point{}, false
		}
	}
	return geo.Point{Lon: lon, Lat: lat}, true
}

// ReadNeTEx reads a NeTEx document.
func ReadNeTEx(r io.Reader, cfg *Feed) (*Data, error) {
	b := newBuilder()
	operators := map[string]string{}
	lineOperator := map[string]string{}
	places := map[string]geo.Point{} // quays and stop places, for stop points without position
	assigned := map[string]string{}
	journeys := map[string]int{}
	patternMode := map[string]string{}
	var patterns []nxPattern

	dec := xml.NewDecoder(r)
	dec.Strict = false
	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "Operator":
			var o struct {
				ID        string `xml:"id,attr"`
				Name      string `xml:"Name"`
				ShortName string `xml:"ShortName"`
			}
			if err = decode(dec, &se, &o); err == nil {
				operators[o.ID] = strings.TrimSpace(o.Name)
			}
		case "Line":
			var l nxLine
			if err = decode(dec, &se, &l); err == nil {
				ref := strings.TrimSpace(l.PublicCode)
				if ref == "" {
					ref = strings.TrimSpace(l.ShortName)
				}
				b.lines[l.ID] = &Line{Ref: cfg.ref(ref), Name: strings.TrimSpace(l.Name), Mode: netexMode(l.Mode), Colour: colour(l.Colour)}
				lineOperator[l.ID] = l.Operator.Ref
			}
		case "ScheduledStopPoint":
			var s nxStop
			if err = decode(dec, &se, &s); err == nil {
				p, _ := s.point()
				b.stops[s.ID] = &Stop{Code: strings.TrimSpace(s.PublicCode), Name: s.Name, Point: p}
			}
		case "Quay":
			var q struct {
				ID       string `xml:"id,attr"`
				Location nxStop `xml:"Centroid"`
			}
			if err = decode(dec, &se, &q); err == nil {
				if p, ok := q.Location.point(); ok {
					places[q.ID] = p
				}
			}
		case "PassengerStopAssignment":
			var a struct {
				Stop nxRef `xml:"ScheduledStopPointRef"`
				Quay nxRef `xml:"QuayRef"`
			}
			if err = decode(dec, &se, &a); err == nil && a.Quay.Ref != "" {
				assigned[a.Stop.Ref] = a.Quay.Ref
			}
		case "ServiceJourneyPattern", "JourneyPattern":
			var p nxPattern
			if err = decode(dec, &se, &p); err == nil {
				patterns = append(patterns, p)
			}
		case "ServiceJourney":
			// Read by hand: its passing times are nine tenths of the file.
			err = readJourney(dec, journeys, patternMode)
		}
		if err != nil {
			return nil, err
		}
	}

	for id, s := range b.stops {
		if s.Point == (geo.Point{}) {
			s.Point = places[assigned[id]]
		}
	}
	for id, l := range b.lines {
		l.Operator = operators[lineOperator[id]]
		if l.Operator == "" && len(operators) == 1 {
			for _, name := range operators {
				l.Operator = name
			}
		}
	}
	for _, p := range patterns {
		line := p.Line.Ref
		if l := b.lines[line]; l != nil && l.Mode == "" {
			l.Mode = netexMode(patternMode[p.ID])
		}
		pts := p.Sequence.Points
		stops := make([]string, 0, len(pts))
		for i, pt := range pts {
			if i > 0 && pt.Order < pts[i-1].Order {
				return nil, fmt.Errorf("pattern %s is not in order", p.ID)
			}
			stops = append(stops, pt.Stop.Ref)
		}
		b.add(line, stops, journeys[p.ID], cfg.headsign(p.Name), "", "")
	}
	d := b.build(cfg)
	if len(d.Patterns) == 0 {
		return nil, fmt.Errorf("no usable journey pattern (%d lines, %d stops, %d patterns)", len(b.lines), len(b.stops), len(patterns))
	}
	return d, nil
}

// decode reads one element into v. The decoder is used through RawToken, which
// does not track the open elements, so the element is fed to a small tree walk.
func decode(dec *xml.Decoder, se *xml.StartElement, v any) error {
	return xml.NewTokenDecoder(&element{dec: dec, first: se}).Decode(v)
}

// element gives the tokens of one element, from its start to its end tag, with
// the namespace prefixes removed.
type element struct {
	dec   *xml.Decoder
	first *xml.StartElement
	depth int
	done  bool
}

func (e *element) Token() (xml.Token, error) {
	if e.done {
		return nil, io.EOF
	}
	if e.first != nil {
		s := *e.first
		e.first, e.depth = nil, 1
		return clean(s), nil
	}
	t, err := e.dec.RawToken()
	if err != nil {
		return nil, err
	}
	switch x := t.(type) {
	case xml.StartElement:
		e.depth++
		return clean(x), nil
	case xml.EndElement:
		e.depth--
		e.done = e.depth == 0
		x.Name.Space = ""
		return x, nil
	}
	return t, nil
}

func clean(s xml.StartElement) xml.StartElement {
	s.Name.Space = ""
	attrs := s.Attr[:0:0]
	for _, a := range s.Attr {
		if a.Name.Space == "" && a.Name.Local != "xmlns" {
			attrs = append(attrs, a)
		}
	}
	s.Attr = attrs
	return s
}

// readJourney counts a journey on its pattern.
func readJourney(dec *xml.Decoder, journeys map[string]int, modes map[string]string) error {
	depth := 1
	mode, pattern := "", ""
	inMode := false
	for depth > 0 {
		tok, err := dec.RawToken()
		if err != nil {
			return err
		}
		switch x := tok.(type) {
		case xml.StartElement:
			depth++
			switch x.Name.Local {
			case "ServiceJourneyPatternRef", "JourneyPatternRef":
				for _, a := range x.Attr {
					if a.Name.Local == "ref" {
						pattern = a.Value
					}
				}
			case "TransportMode":
				inMode = depth == 2
			}
		case xml.CharData:
			if inMode {
				mode = string(x)
			}
		case xml.EndElement:
			depth--
			inMode = false
		}
	}
	if pattern != "" {
		journeys[pattern]++
		if mode != "" {
			modes[pattern] = mode
		}
	}
	return nil
}
