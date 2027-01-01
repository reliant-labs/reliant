package naming

import (
	"slices"
	"testing"

	"github.com/jinzhu/inflection"
)

func TestSingularize(t *testing.T) {
	for in, want := range map[string]string{
		// -ve nouns, which inflection reads as -fe/-f.
		"machine_drives": "machine_drive",
		"MachineDrives":  "MachineDrive",
		"DRIVES":         "DRIVE",
		"curves":         "curve",
		"reserves":       "reserve",
		"waves":          "wave",
		"valves":         "valve",
		"olives":         "olive",
		"sleeves":        "sleeve",
		"twelves":        "twelve",
		"saves":          "save",
		// The real -f/-fe nouns, compounds included.
		"knives":       "knife",
		"PenKnives":    "PenKnife",
		"lives":        "life",
		"player_lives": "player_life",
		"midwives":     "midwife",
		"leaves":       "leaf",
		"thieves":      "thief",
		"loaves":       "loaf",
		"hooves":       "hoof",
		"shelves":      "shelf",
		"bookshelves":  "bookshelf",
		"halves":       "half",
		"BookSHELVES":  "BookSHELF",
		"wolves":       "wolf",
		"calves":       "calf",
		// Everything else is inflection's answer.
		"":           "",
		"users":      "user",
		"categories": "category",
		"statuses":   "status",
		"people":     "person",
		"drive":      "drive",
	} {
		if got := Singularize(in); got != want {
			t.Errorf("Singularize(%q) = %q, want %q", in, got, want)
		}
	}
}

// A name inflection already had right must not move: existing projects' entity
// names are derived from it.
func TestSingularize_KeepsWhatWasRight(t *testing.T) {
	for _, plural := range []string{
		"shelves", "selves", "elves", "halves", "calves", "wolves", "scarves", "wharves", "dwarves",
		"knives", "lives", "wives", "archives", "natives", "moves", "hives", "project_org_moves", "ProjectOrgMoves",
	} {
		if got, was := Singularize(plural), inflection.Singular(plural); got != was {
			t.Errorf("Singularize(%q) = %q, was %q", plural, got, was)
		}
	}
}

// Every noun must be reachable from the plural forge births its table under.
func TestSingularForms_InvertPluralize(t *testing.T) {
	for _, noun := range []string{
		"Cafe", "Safe", "Serf", "Golf", "Gulf", "Surf", "Turf", "Strife", "Carafe", "Drive", "Curve",
		"Knife", "Shelf", "Leaf", "Thief", "Proof", "User", "Category",
	} {
		if forms := SingularForms(Pluralize(noun)); !slices.Contains(forms, noun) {
			t.Errorf("SingularForms(%q) = %v, want it to hold %q", Pluralize(noun), forms, noun)
		}
	}
	if forms := SingularForms("users"); len(forms) != 1 {
		t.Errorf("SingularForms(users) = %v, want one form", forms)
	}
}
