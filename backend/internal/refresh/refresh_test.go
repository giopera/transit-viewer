package refresh

import (
	"slices"
	"testing"
	"time"

	"github.com/giopera/transit-viewer/backend/internal/feeds"
)

func TestTonight(t *testing.T) {
	day := func(n int) *time.Time { d := time.Date(2026, 6, n, 3, 0, 0, 0, time.UTC); return &d }
	list := []*feeds.Feed{{ID: "new"}, {ID: "old"}, {ID: "recent"}, {ID: "failing"}, {ID: "off", Disabled: true}}
	rows := map[string]Row{
		"old":     {Checked: day(10), Loaded: day(1)},
		"recent":  {Checked: day(20), Loaded: day(20)},
		"failing": {Checked: day(15), Failures: 3}, // never loaded: counts as three days older
	}
	if got := Tonight(list, rows, 3); !slices.Equal(got, []string{"new", "old", "failing"}) {
		t.Errorf("tonight: %v", got)
	}
	if got := Tonight(list, rows, 10); len(got) != 4 {
		t.Errorf("a disabled feed is in the list, or one is missing: %v", got)
	}
}

func TestParseCatalogue(t *testing.T) {
	out := map[int64]string{}
	n, err := ParseCatalogue([]byte(`<html><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"searchResults":[
		{"objectId": 12, "lastModificationDate": "2026-05-01T10:00:00"}, {"objectId": "13", "lastModificationDate": 1770000000}]}}}</script></html>`), out)
	if err != nil || n != 2 || out[12] != "2026-05-01T10:00:00" || out[13] != "1770000000" {
		t.Errorf("%d %v %v", n, out, err)
	}
	if _, err := ParseCatalogue([]byte("<html>maintenance</html>"), out); err == nil {
		t.Error("a page without data must be an error, not an empty catalogue")
	}
}
