package naming

import (
	"slices"
	"strings"
	"unicode"

	"github.com/jinzhu/inflection"
)

// The nouns in -f/-fe that take a -ves plural. inflection turns EVERY -ves
// into -fe (or -f after l and r), so `machine_drives` read as MachineDrife and
// `leaves` as Leafe. Any other -ves noun ends in -ve in the singular: drive,
// curve, archive, olive.
//
// fNounSuffixes also match a compound (bookshelves, midwives); no -ve noun
// ends in one. fNounWords match a whole word only, because one does: olives
// ends in lives, sleeves' neighbours in leaves. The last row is not English
// but forge's own: Pluralize("golf") is "golves", and a table born that way
// must read back.
var (
	fNounSuffixes = []string{
		"knives", "wives", "shelves", "selves", "halves", "calves", "wolves",
		"scarves", "wharves", "dwarves", "thieves", "loaves",
	}
	fNounWords = []string{
		"lives", "afterlives", "leaves", "hooves", "elves", "sheaves",
		"golves", "gulves", "surves", "turves", "kerves", "strives", "caraves",
	}
	// feNouns are the ones above whose singular ends in -fe.
	feNouns = []string{"knives", "wives", "lives", "strives", "caraves"}
)

// Singularize returns the English singular of a word, or of the last word of
// a snake_case, kebab-case or PascalCase name.
func Singularize(s string) string {
	word := strings.ToLower(lastWord(s))
	if !strings.HasSuffix(word, "ves") {
		return inflection.Singular(s)
	}
	endsIn := func(noun string) bool { return strings.HasSuffix(word, noun) }
	if !slices.Contains(fNounWords, word) && !slices.ContainsFunc(fNounSuffixes, endsIn) {
		return s[:len(s)-1]
	}
	end := "f"
	if slices.ContainsFunc(feNouns, endsIn) {
		end = "fe"
	}
	stem, ves := s[:len(s)-3], s[len(s)-3:]
	if ves == strings.ToUpper(ves) {
		end = strings.ToUpper(end)
	}
	return stem + end
}

// SingularForms returns every singular a plural may stand for, the likeliest
// first: Singularize's, then the one inflection inverts its own plural to when
// that differs. `caves` is Cave, but it is also the plural forge births the
// entity Cafe under; a caller that knows which names exist picks with it.
func SingularForms(s string) []string {
	first := Singularize(s)
	if other := inflection.Singular(s); other != first {
		return []string{first, other}
	}
	return []string{first}
}

// lastWord returns the last word of a snake_case, kebab-case or PascalCase
// name: `Drives` of MachineDrives.
func lastWord(s string) string {
	s = s[strings.LastIndexAny(s, "_-")+1:]
	runes := []rune(s)
	for i := len(runes) - 2; i > 0; i-- {
		if unicode.IsUpper(runes[i]) && unicode.IsLower(runes[i+1]) {
			return string(runes[i:])
		}
	}
	return s
}
