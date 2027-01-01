package components

import (
	"regexp"
	"strings"
	"testing"
)

// The filter toolbar ships verbatim into every frontend that installs it.
// These guards pin the contract its header comment promises. Interaction
// coverage lives in testdata/interactions/filter_toolbar.test.tsx.
// Sources are compared with whitespace collapsed, so prettier's line breaks
// never fail a guard.

func filterToolbarSource(t *testing.T) string {
	t.Helper()
	src, err := NewLibrary().Get("filter_toolbar")
	if err != nil {
		t.Fatal(err)
	}
	return src
}

// topLevelDecl ends a declaration's span at the next one.
var topLevelDecl = regexp.MustCompile(`\n(export |function |const |/\*\*)`)

// filterToolbarDecl returns one top-level declaration, from decl to the next
// top-level declaration, whitespace collapsed, so a guard reads only the
// component it is about.
func filterToolbarDecl(t *testing.T, src, decl string) string {
	t.Helper()
	start := strings.Index(src, decl)
	if start < 0 {
		t.Fatalf("filter_toolbar.tsx no longer declares %q", decl)
	}
	rest := src[start+len(decl):]
	if end := topLevelDecl.FindStringIndex(rest); end != nil {
		rest = rest[:end[0]]
	}
	return collapse(decl + rest)
}

func requireContainsAll(t *testing.T, what, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("%s no longer contains %q", what, want)
		}
	}
}

// TestFilterToolbarExportsItsAPI: reliant vendors this file byte for byte, so
// an export renamed or dropped here breaks every list that filters with it.
func TestFilterToolbarExportsItsAPI(t *testing.T) {
	t.Parallel()
	requireContainsAll(t, "filter_toolbar.tsx", collapse(filterToolbarSource(t)),
		"export function filterChipClass(on: boolean): string",
		"export function FilterBar({ label, active = 0, onClear, trailing, className, testId, children, }: FilterBarProps)",
		"export function FilterSearch({ value, onChange, placeholder, label, testId, className, }: FilterSearchProps)",
		"export function FilterChip({ on, onClick, count, title, testId, children }: FilterChipProps)",
		"export function FilterMenu({ label, value, options, onChange, note, testId }: FilterMenuProps)",
		"export function FilterMultiMenu({ label, values, options, onChange, note, testId, }: FilterMultiMenuProps)",
		"export interface FilterMenuOption { value: string; label: string;",
		"values: readonly string[]; options: FilterMenuOption[]; onChange: (values: string[]) => void;",
		"value?: string; options: FilterMenuOption[]; onChange: (value: string | undefined) => void;",
		"export default FilterBar;",
	)
}

// TestFilterChipReadsSetAtAGlance: a set chip is filled with the accent tint
// and an unset one is not, the chip says whether it is pressed, and its count
// is drawn but kept out of its accessible name.
func TestFilterChipReadsSetAtAGlance(t *testing.T) {
	t.Parallel()
	src := filterToolbarSource(t)
	classFn := filterToolbarDecl(t, src, "export function filterChipClass")
	set, unset, ok := strings.Cut(classFn, `" : "`)
	if !ok {
		t.Fatalf("filterChipClass no longer picks between a set and an unset class:\n%s", classFn)
	}
	if !strings.Contains(set, "bg-accent-surface") || strings.Contains(unset, "bg-accent-surface") {
		t.Errorf("only a SET chip is filled with the accent tint (bg-accent-surface):\n%s", classFn)
	}
	requireContainsAll(t, "FilterChip", filterToolbarDecl(t, src, "export function FilterChip("),
		"aria-pressed={on}",
		"className={filterChipClass(on)}",
		"{count !== undefined && <Count value={count} on={on} />}",
	)
	requireContainsAll(t, "Count", filterToolbarDecl(t, src, "function Count("), `aria-hidden="true"`)
}

// TestFilterBarNamesHowManyFiltersAreSet: the bar is a named group, and
// "Clear filters" appears only when a filter is set and says how many.
func TestFilterBarNamesHowManyFiltersAreSet(t *testing.T) {
	t.Parallel()
	requireContainsAll(t, "FilterBar", filterToolbarDecl(t, filterToolbarSource(t), "export function FilterBar("),
		`role="group" aria-label={label}`,
		"{active > 0 && onClear && (",
		"onClick={onClear}",
		"Clear filters",
		"· {active}",
	)
}

// TestFilterMenuPicksOne: unset, the chip reads the dimension alone; set, it
// reads "Kind: StatefulSet" and a × clears it to undefined. Options are radio
// items whose counts stay out of their names, and picking one closes the menu.
func TestFilterMenuPicksOne(t *testing.T) {
	t.Parallel()
	src := filterToolbarSource(t)
	requireContainsAll(t, "FilterMenu", filterToolbarDecl(t, src, "export function FilterMenu("),
		`<span className="font-normal opacity-80">{label}:</span> {current?.label ?? value}`,
		"const set = value !== undefined;",
		"{set && (",
		") : ( label )}",
		`selection: "single"`,
		"checked: option.value === value",
		"onClick: () => onChange(option.value)",
		"onClick={() => onChange(undefined)}",
		"aria-label={`Clear ${label.toLowerCase()} filter`}",
		"<OptionCount count={option.count} />",
	)
	requireContainsAll(t, "OptionCount", filterToolbarDecl(t, src, "function OptionCount("), `aria-hidden="true"`)
}

// TestFilterMultiMenuPicksAny: options are checkbox items, toggling one keeps
// the menu open (a second value is one more click), the set chip names the
// first value and how many more ("Action: Promoted +1"), and a × clears every
// value at once.
func TestFilterMultiMenuPicksAny(t *testing.T) {
	t.Parallel()
	body := filterToolbarDecl(t, filterToolbarSource(t), "export function FilterMultiMenu(")
	requireContainsAll(t, "FilterMultiMenu", body,
		`selection: "multiple"`,
		"checked: values.includes(option.value)",
		"keepOpen: true",
		"onClick: () => toggle(option.value)",
		"values.includes(value) ? values.filter((v) => v !== value) : [...values, value]",
		`<span className="font-normal opacity-80">{label}:</span> {first}`,
		`{values.length > 1 && <span className="tabular-nums">+{values.length - 1}</span>}`,
		"onClick={() => onChange([])}",
		"aria-label={`Clear ${label.toLowerCase()} filter`}",
	)
	// The shared menu owns dismissal and focus; checkbox choices keep it open.
	if strings.Contains(body, "setOpen(") {
		t.Error("FilterMultiMenu must delegate dismissal to DropdownMenu")
	}
}

// TestFilterMenusCarryANote: both menus can say what their options leave out
// ("Showing the top 100") on a line under them, inside the menu.
func TestFilterMenusCarryANote(t *testing.T) {
	t.Parallel()
	src := filterToolbarSource(t)
	for _, decl := range []string{"export function FilterMenu(", "export function FilterMultiMenu("} {
		requireContainsAll(t, decl, filterToolbarDecl(t, src, decl), "{note && <MenuNote>{note}</MenuNote>}")
	}
	for _, decl := range []string{"export interface FilterMenuProps {", "export interface FilterMultiMenuProps {"} {
		requireContainsAll(t, decl, filterToolbarDecl(t, src, decl), "note?: React.ReactNode;")
	}
}

// TestFilterToolbarIsFoundBySearch: `forge ui component search filter` is how
// a reader finds it beside filter_bar.
func TestFilterToolbarIsFoundBySearch(t *testing.T) {
	t.Parallel()
	lib := NewLibrary()
	for _, query := range []string{"filter", "multi-select filter", "filter toolbar"} {
		found := false
		for _, entry := range lib.Search(query) {
			if entry.Name == "filter_toolbar" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("search %q does not find filter_toolbar", query)
		}
	}
}
