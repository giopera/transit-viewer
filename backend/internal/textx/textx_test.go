package textx

import "testing"

func TestRef(t *testing.T) {
	for in, want := range map[string]string{"03/": "3/", "Linea 3": "3", "N1": "n1", "S 5": "s5", "0": "0", "5/": "5/", "Circolare Dx": "circolaredx", "E-012": "e12"} {
		if got := Ref(in); got != want {
			t.Errorf("Ref(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSameName(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"P.za Garibaldi", "Garibaldi", true},
		{"VIA DELLA CHIMERA, 87", "Chimera 87", true},
		{"Brescia, Carpaccio 1", "Via Carpaccio", true},
		{"Stazione FS", "Stazione Centrale", true},
		{"Cavour", "Mazzini", false},
		{"Via Roma 3", "Via Milano 3", false},
		{"", "Mazzini", true},
		{"Emanuelle", "Emanuele", true},
	} {
		if got := SameName(c.a, c.b); got != c.same {
			t.Errorf("SameName(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
