package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseFilter(t *testing.T) {
	for query, want := range map[string]string{
		"bbox=9,45,10,46&match=same,differs&issue=gap": "",
		"":                         "bbox is required",
		"bbox=9,45,10":             "bbox must be",
		"bbox=10,45,9,46":          "bbox must be",
		"bbox=NaN,45,9,46":         "bbox must be",
		"bbox=9,45,10,46&match=x":  "match must be among",
		"bbox=9,45,10,46&modes=x":  "modes must be among",
		"bbox=9,45,10,46&issue=a'": "issue must be",
	} {
		f, err := parseFilter(httptest.NewRequest("GET", "/v1/routes?"+query, nil), true, "point")
		if want == "" {
			if err != nil || len(f.args) != 6 || strings.Contains(f.where(), "gap") {
				t.Errorf("%s: %v %+v", query, err, f)
			}
		} else if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", query, err, want)
		}
	}
}
