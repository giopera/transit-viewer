// Package textx compares names and line numbers written by different people.
package textx

import (
	"regexp"
	"strings"
	"unicode"
)

var fold = strings.NewReplacer("à", "a", "á", "a", "â", "a", "ä", "a", "è", "e", "é", "e", "ê", "e", "ë", "e", "ì", "i", "í", "i", "î", "i",
	"ò", "o", "ó", "o", "ô", "o", "ö", "o", "ù", "u", "ú", "u", "û", "u", "ü", "u", "ç", "c", "ñ", "n", "ß", "ss", "’", "'")

// Fold is s in lower case without accents.
func Fold(s string) string { return fold.Replace(strings.ToLower(s)) }

// Ref is a line number to compare: "Linea 03/ " and "3/" are the same, "3" and
// "3/" (barrato) are not.
func Ref(s string) string {
	s = strings.TrimSpace(Fold(s))
	for _, p := range []string{"linea ", "line ", "bus "} {
		s = strings.TrimPrefix(s, p)
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '/' || r == '+' {
			b.WriteRune(r)
		}
	}
	s = b.String()
	return zeros.ReplaceAllString(s, "$1$2")
}

var (
	zeros   = regexp.MustCompile(`(^|[^0-9])0+([1-9])`) // "A010" is "A10"
	variant = regexp.MustCompile(`^(.*[0-9])(/?[a-z]{1,2}|/[0-9]*|-[0-9a-z]+)$`)
)

// RefBase is the number without the letter of a variant: "43A" and "434/R" are
// 43 and 434. A number without a variant is itself.
func RefBase(s string) string {
	s = Ref(s)
	if m := variant.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

// Words that say little about which place a name means.
var stop = map[string]bool{"via": true, "viale": true, "v": true, "vle": true, "piazza": true, "p": true, "pza": true, "pzza": true, "piazzale": true,
	"ple": true, "corso": true, "c": true, "cso": true, "strada": true, "str": true, "largo": true, "lgo": true, "di": true, "del": true, "della": true,
	"dei": true, "delle": true, "degli": true, "dell": true, "da": true, "dal": true, "a": true, "al": true, "alla": true, "e": true, "il": true, "la": true,
	"lo": true, "l": true, "i": true, "le": true, "d": true, "fermata": true, "fr": true, "fronte": true, "dir": true, "direzione": true, "ang": true,
	"angolo": true, "n": true, "nr": true, "bus": true, "s": true, "san": true, "santa": true, "sant": true, "santo": true, "in": true}

func words(s string) []string {
	return strings.FieldsFunc(Fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// SameName reports whether two stop names can mean the same place. It is
// lenient on purpose (abbreviations, word order, house numbers, the town put in
// front): it says no only when no meaningful word of one is in the other.
func SameName(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return true // nothing to compare
	}
	wa, wb := words(a), words(b)
	strong := false
	for _, x := range wa {
		if stop[x] || isNumber(x) {
			continue
		}
		strong = true
		for _, y := range wb {
			if stop[y] || isNumber(y) {
				continue
			}
			if x == y || (len(x) >= 3 && strings.HasPrefix(y, x)) || (len(y) >= 3 && strings.HasPrefix(x, y)) || near(x, y) {
				return true
			}
		}
	}
	if !strong { // only generic words and numbers: compare as they are
		return strings.Join(wa, " ") == strings.Join(wb, " ")
	}
	return false
}

func isNumber(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
}

// near: one letter of difference in a word of six or more.
func near(a, b string) bool {
	if len(a) < 6 || len(b) < 6 || len(a)-len(b) > 1 || len(b)-len(a) > 1 {
		return false
	}
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	if len(a) == len(b) {
		return a[i+1:] == b[i+1:]
	}
	if len(a) > len(b) {
		return a[i+1:] == b[i:]
	}
	return a[i:] == b[i+1:]
}

// Legal forms and words that do not tell a company from another.
var company = map[string]bool{"spa": true, "srl": true, "scarl": true, "scrl": true, "snc": true, "sas": true, "soc": true, "societa": true, "consortile": true,
	"azienda": true, "trasporti": true, "trasporto": true, "autolinee": true, "autoservizi": true, "mobilita": true, "pubblici": true, "pubblico": true,
	"regionale": true, "consorzio": true, "gruppo": true, "autotrasporti": true, "servizi": true, "linee": true, "and": true, "del": true, "dei": true,
	"della": true, "delle": true, "per": true, "con": true, "socio": true, "unico": true, "urbano": true, "extraurbano": true}

// SameCompany reports whether two names can be the same operator: a word in
// common, or one written as the initials of the other.
func SameCompany(a, b string) bool {
	strong := func(s string) (out []string, initials string) {
		for _, w := range words(strings.ReplaceAll(s, ".", "")) {
			if len(w) > 2 || len(words(s)) == 1 {
				initials += w[:1]
			}
			if !company[w] && len(w) > 1 {
				out = append(out, w)
			}
		}
		return
	}
	wa, ia := strong(a)
	wb, ib := strong(b)
	if len(wa) == 0 || len(wb) == 0 {
		return true
	}
	for _, x := range wa {
		if len(x) >= 3 && strings.HasPrefix(ib, x) {
			return true
		}
		for _, y := range wb {
			if x == y || len(x) >= 4 && strings.HasPrefix(y, x) || len(y) >= 4 && strings.HasPrefix(x, y) || len(y) >= 3 && strings.HasPrefix(ia, y) {
				return true
			}
		}
	}
	return false
}
