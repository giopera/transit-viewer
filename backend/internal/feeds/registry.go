package feeds

import (
	"crypto/sha1"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Trust says which parts of a feed can be believed. The comparison reports a
// difference with OSM only on the parts marked true; the others are still used
// to look for matches, with more tolerance.
type Trust struct {
	Positions bool `json:"positions"`  // stops are where the feed says, within some metres
	StopNames bool `json:"stop_names"` // names of the stops, as written on the pole
	StopCodes bool `json:"stop_codes"` // stop_code is the number on the pole (ref=* in OSM)
	Sequences bool `json:"sequences"`  // the trips stop at all the stops listed, in that order
	LineRefs  bool `json:"line_refs"`  // the number of the line is the one passengers see
	LineNames bool `json:"line_names"` // the name of the line describes its route
	Colours   bool `json:"colours"`    // colours are the operator's, not invented or a default
	Operators bool `json:"operators"`  // the agency is the company that runs the line
	Headsigns bool `json:"headsigns"`  // destinations are the ones on the vehicle
	Shapes    bool `json:"shapes"`     // the path was surveyed by the operator, NOT computed on OSM
	IDs       bool `json:"ids"`        // route, stop and trip ids are the operator's and stable (gtfs:* tags)
	Complete  bool `json:"complete"`   // all the lines of the operator are there: one missing is suspended
}

// Feed is one source.
type Feed struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Area   string `json:"area,omitempty"`
	Source string `json:"source"`          // busone or nap
	Asset  int64  `json:"asset,omitempty"` // nap: number of the resource
	URL    string `json:"url,omitempty"`   // instead of the usual address of the source
	// Disabled feeds stay in the list, with the reason in Note, but are not read.
	Disabled bool `json:"disabled,omitempty"`

	Trust Trust  `json:"trust"`
	Note  string `json:"note,omitempty"` // why the flags are what they are

	// Small corrections of how a feed is written.
	RefPattern      string `json:"ref_pattern,omitempty"`      // regular expression whose first group is the line number
	HeadsignPattern string `json:"headsign_pattern,omitempty"` // the same for the destination
	NamePattern     string `json:"name_pattern,omitempty"`     // the same for the name of the stops
	CodePattern     string `json:"code_pattern,omitempty"`     // the same for the number of the stops
	NameColumn      string `json:"name_column,omitempty"`      // GTFS: column with the stop name, if not stop_name

	refRE, headRE, nameRE, codeRE *regexp.Regexp
}

func capture(re *regexp.Regexp, s string) string {
	s = strings.TrimSpace(s)
	if re != nil {
		if m := re.FindStringSubmatch(s); len(m) > 1 {
			return strings.TrimSpace(m[1])
		}
	}
	return s
}

func (f *Feed) ref(s string) string      { return capture(f.refRE, s) }
func (f *Feed) headsign(s string) string { return capture(f.headRE, s) }

// Page is where a person can read about the feed.
func (f *Feed) Page() string {
	if f.Source == "nap" {
		return fmt.Sprintf("https://www.cciss.it/nap/mmtis/public/it/catalog/Asset/%d", f.Asset)
	}
	return "https://proxy.busone.app/" + strings.TrimPrefix(f.ID, "busone-") + "/"
}

// Download is the address of the data.
func (f *Feed) Download() string {
	if f.URL != "" {
		return f.URL
	}
	if f.Source == "nap" {
		return fmt.Sprintf("https://www.cciss.it/nap/mmtis/public/api/v1/download/blob/Asset/%d/checkedResource", f.Asset)
	}
	return "https://proxy.busone.app/" + f.ID + "/gtfs.zip"
}

//go:embed feeds.json
var registryJSON []byte

// registry is the format of feeds.json: the flags of a source, which each of
// its feeds can change one by one.
type registry struct {
	Defaults map[string]json.RawMessage `json:"defaults"` // by source
	Feeds    []json.RawMessage          `json:"feeds"`
}

// Load returns the feeds, with the changes of an optional local file: same
// format, feeds with a known id change only the fields they give, others are added.
func Load(overrides string) ([]*Feed, error) {
	var base registry
	if err := strictJSON(registryJSON, &base); err != nil {
		return nil, fmt.Errorf("feeds.json: %w", err)
	}
	list, err := apply(nil, base, base.Defaults)
	if err != nil {
		return nil, fmt.Errorf("feeds.json: %w", err)
	}
	if overrides != "" {
		b, err := os.ReadFile(overrides)
		if err != nil {
			return nil, err
		}
		var local registry
		if err := strictJSON(b, &local); err != nil {
			return nil, fmt.Errorf("%s: %w", overrides, err)
		}
		if local.Defaults != nil {
			return nil, fmt.Errorf("%s: defaults can only be changed in feeds.json; set the flags on each feed", overrides)
		}
		if list, err = apply(list, local, base.Defaults); err != nil {
			return nil, fmt.Errorf("%s: %w", overrides, err)
		}
	}
	return list, nil
}

func strictJSON(b []byte, v any) error {
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields() // a misspelt flag must not be ignored
	return d.Decode(v)
}

func apply(list []*Feed, r registry, defaults map[string]json.RawMessage) ([]*Feed, error) {
	for _, raw := range r.Feeds {
		var id struct{ ID, Source string }
		if err := json.Unmarshal(raw, &id); err != nil {
			return nil, err
		}
		if id.ID == "" {
			return nil, fmt.Errorf("a feed without id: %s", raw)
		}
		at := slices.IndexFunc(list, func(f *Feed) bool { return f.ID == id.ID })
		var f *Feed
		if at >= 0 {
			f = list[at]
		} else {
			f = &Feed{}
			if d, ok := defaults[id.Source]; ok {
				if err := strictJSON(d, &f.Trust); err != nil {
					return nil, fmt.Errorf("defaults of %s: %w", id.Source, err)
				}
			}
			list = append(list, f)
		}
		if err := strictJSON(raw, f); err != nil { // only the fields given change, also inside trust
			return nil, fmt.Errorf("%s: %w", id.ID, err)
		}
		if f.Source != "busone" && f.Source != "nap" {
			return nil, fmt.Errorf("%s: source must be busone or nap", f.ID)
		}
		if f.Source == "nap" && f.Asset == 0 && f.URL == "" {
			return nil, fmt.Errorf("%s: asset is missing", f.ID)
		}
		for _, x := range []struct {
			name, pattern string
			re            **regexp.Regexp
		}{{"ref_pattern", f.RefPattern, &f.refRE}, {"headsign_pattern", f.HeadsignPattern, &f.headRE}, {"name_pattern", f.NamePattern, &f.nameRE}, {"code_pattern", f.CodePattern, &f.codeRE}} {
			*x.re = nil
			if x.pattern == "" {
				continue
			}
			re, err := regexp.Compile(x.pattern)
			if err != nil {
				return nil, fmt.Errorf("%s: %s: %w", f.ID, x.name, err)
			}
			*x.re = re
		}
	}
	return list, nil
}

// readerVersion must grow when the readers extract something different, so that
// the feeds already loaded are read again.
const readerVersion = 1

// Reader identifies how the feed is read: the program and the options of the feed that count.
func (f *Feed) Reader() string {
	h := sha1.Sum(fmt.Append(nil, f.Download(), f.RefPattern, f.HeadsignPattern, f.NamePattern, f.CodePattern, f.NameColumn, f.Trust.Shapes))
	return fmt.Sprintf("%d-%x", readerVersion, h[:6])
}
