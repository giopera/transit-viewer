package feeds

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRegistry(t *testing.T) {
	list, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range list {
		if seen[f.ID] {
			t.Errorf("%s is twice in feeds.json", f.ID)
		}
		seen[f.ID] = true
		if f.Name == "" {
			t.Errorf("%s has no name", f.ID)
		}
	}
	i := slices.IndexFunc(list, func(f *Feed) bool { return f.ID == "cotral" })
	if i < 0 || list[i].Trust.LineRefs || !list[i].Trust.Positions {
		t.Fatal("the flags of a feed must change those of its source one by one")
	}

	write := func(s string) string {
		p := filepath.Join(t.TempDir(), "feeds.json")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	local, err := Load(write(`{"feeds": [{"id": "cotral", "trust": {"positions": false}}, {"id": "nap-x", "source": "nap", "asset": 7, "trust": {"colours": true}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if f := local[i]; f.Trust.Positions || !f.Trust.StopNames || f.Name != "COTRAL" {
		t.Errorf("override of one flag: %+v", f)
	}
	if f := local[len(local)-1]; f.ID != "nap-x" || !f.Trust.Colours || !f.Trust.IDs {
		t.Errorf("added feed: %+v", f)
	}
	for _, bad := range []string{
		`{"feeds": [{"id": "cotral", "trust": {"position": false}}]}`, // misspelt flag
		`{"feeds": [{"id": "x", "source": "nap"}]}`,
		`{"feeds": [{"id": "x", "source": "web"}]}`,
		`{"feeds": [{"id": "cotral", "ref_pattern": "("}]}`,
	} {
		if _, err := Load(write(bad)); err == nil {
			t.Errorf("accepted: %s", bad)
		}
	}
}

func archive(t *testing.T, files map[string]string) *zip.Reader {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, text := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(text))
	}
	w.Close()
	z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return z
}

var gtfs = map[string]string{
	"agency.txt": "agency_id,agency_name\n1,Azienda\n",
	"stops.txt": "\ufeffstop_id,stop_code,stop_name,stop_lat,stop_lon,location_type\n" +
		"a,101,\"Piazza  Roma, 1\",41.90,12.40,\nb,102,Via Milano,41.90,12.41,0\nc,103,Stazione,41.90,12.42,0\nz,,Zero,0,0,0\nst,,Padre,41.9,12.4,1\n",
	"routes.txt":   "route_id,agency_id,route_short_name,route_long_name,route_type,route_color\nr1,1,L48 A,Roma - Stazione,3,FF0000\nr2,1,L48 A,Stazione - Roma,3,FF0000\nr3,1,9,Sospesa,0,\n",
	"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\nw,1,1,1,1,1,0,0,20260101,20261231\nold,1,1,1,1,1,1,1,20250101,20250201\n",
	"trips.txt":    "route_id,service_id,trip_id,trip_headsign,shape_id\nr1,w,t1,Stazione,s\nr1,w,t2,Stazione,s\nr2,w,t3,Roma,\nr3,old,t4,,\n",
	"stop_times.txt": "trip_id,stop_id,stop_sequence\nt1,b,2\nt1,a,1\nt1,z,3\nt1,c,4\nt2,a,1\nt2,b,2\nt2,z,3\nt2,c,4\n" +
		"t3,c,1\nt3,b,2\nt3,a,3\nt4,a,1\nt4,b,2\n",
	"shapes.txt": "shape_id,shape_pt_lat,shape_pt_lon,shape_pt_sequence\ns,41.90,12.42,2\ns,41.90,12.40,1\n",
}

func feed(t *testing.T, extra string) *Feed {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f.json")
	if err := os.WriteFile(p, []byte(`{"feeds": [{"id": "test", "source": "nap", "asset": 1`+extra+`}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return l[len(l)-1]
}

func TestGTFS(t *testing.T) {
	today := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	f := feed(t, `, "ref_pattern": "^L(\\S+)", "trust": {"shapes": true}`)
	d, err := ReadGTFS(archive(t, gtfs), f, today)
	if err != nil {
		t.Fatal(err)
	}
	// The two routes with the same number are the two directions of one line; the
	// tram has no trips in these weeks.
	if len(d.Lines) != 1 || len(d.Patterns) != 2 {
		t.Fatalf("%d lines, %d patterns: %+v", len(d.Lines), len(d.Patterns), d.Lines)
	}
	l := d.Lines[0]
	if l.Ref != "48" || l.Mode != "bus" || l.Colour != "#FF0000" || l.Operator != "Azienda" || len(l.IDs) != 2 {
		t.Errorf("line: %+v", l)
	}
	for _, p := range d.Patterns {
		var names []string
		for _, s := range p.Stops {
			names = append(names, d.Stops[s].Name)
		}
		if p.Headsign == "Stazione" {
			if got := strings.Join(names, "|"); got != "Piazza Roma, 1|Via Milano|Stazione" {
				t.Errorf("stops: %s", got)
			}
			if len(p.Shape) != 2 || p.Shape[0].Lon != 12.40 {
				t.Errorf("shape: %v", p.Shape)
			}
		}
	}
	if !slices.ContainsFunc(d.Problems, func(p Problem) bool { return p.Count == 1 }) {
		t.Errorf("the stop at 0,0 is not among the problems: %+v", d.Problems)
	}

	// Saved and opened again.
	dir := t.TempDir()
	if err := d.Save(dir, "test"); err != nil {
		t.Fatal(err)
	}
	e, err := Open(dir, "test")
	if err != nil || len(e.Stops) != len(d.Stops) || e.Lines[0].Ref != "48" {
		t.Errorf("open: %v", err)
	}
}

const netex = `<?xml version="1.0" encoding="UTF-8"?>
<PublicationDelivery xmlns="http://www.netex.org.uk/netex" xmlns:gml="http://www.opengis.net/gml/3.2"><dataObjects>
<Operator id="op"><Name>Azienda</Name></Operator>
<Line id="l1" version="1"><Name>Roma - Stazione</Name><TransportMode>bus</TransportMode><PublicCode>7</PublicCode><OperatorRef ref="op"/></Line>
<ScheduledStopPoint id="a"><Name>Piazza Roma</Name><Location><Longitude>12.40</Longitude><Latitude>41.90</Latitude></Location><PublicCode>101</PublicCode></ScheduledStopPoint>
<ScheduledStopPoint id="b"><Name>Stazione</Name></ScheduledStopPoint>
<Quay id="q"><Centroid><Location><gml:pos>41.90 12.42</gml:pos></Location></Centroid></Quay>
<PassengerStopAssignment id="x"><ScheduledStopPointRef ref="b"/><QuayRef ref="q"/></PassengerStopAssignment>
<ServiceJourneyPattern id="p"><Name>Stazione</Name><RouteView><LineRef ref="l1"/></RouteView><pointsInSequence>
<StopPointInJourneyPattern id="1" order="1"><ScheduledStopPointRef ref="a"/></StopPointInJourneyPattern>
<StopPointInJourneyPattern id="2" order="2"><ScheduledStopPointRef ref="b"/></StopPointInJourneyPattern>
</pointsInSequence></ServiceJourneyPattern>
<ServiceJourney id="j"><ServiceJourneyPatternRef ref="p"/><passingTimes><TimetabledPassingTime id="t"><DepartureTime>08:00:00</DepartureTime></TimetabledPassingTime></passingTimes></ServiceJourney>
</dataObjects></PublicationDelivery>`

func TestNeTEx(t *testing.T) {
	d, err := ReadNeTEx(strings.NewReader(netex), feed(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Lines) != 1 || d.Lines[0].Ref != "7" || d.Lines[0].Operator != "Azienda" || d.Lines[0].Mode != "bus" {
		t.Fatalf("lines: %+v", d.Lines)
	}
	if len(d.Patterns) != 1 || len(d.Patterns[0].Stops) != 2 || d.Patterns[0].Trips != 1 {
		t.Fatalf("patterns: %+v", d.Patterns)
	}
	if s := d.Stops[d.Patterns[0].Stops[1]]; s.Lon != 12.42 || s.Name != "Stazione" {
		t.Errorf("the stop takes its position from the quay: %+v", s)
	}
}
