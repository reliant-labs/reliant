package runbookgen

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/obsdash"
	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// AdoptResult is what Adopt did, or with dryRun would do.
type AdoptResult struct {
	// Source is the legacy file read: runbook.LegacyFile. It is never
	// changed.
	Source string `json:"source"`
	// Written are the new pages, in source order.
	Written []AdoptedPage `json:"written"`
	// Skipped are the source's sections that became no page, and why.
	Skipped []AdoptSkip `json:"skipped"`
	DryRun  bool        `json:"dry_run"`
}

// AdoptedPage is one page Adopt wrote.
type AdoptedPage struct {
	Name  string        `json:"name"`
	Path  string        `json:"path"`
	Kind  runbook.Kind  `json:"kind"`
	Binds runbook.Binds `json:"binds"`
}

// AdoptSkip is one section Adopt left out.
type AdoptSkip struct {
	// Section is the section's heading path ("Common alerts / ServiceSilent").
	Section string `json:"section"`
	Reason  string `json:"reason"`
}

// ErrNoLegacyRunbook is Adopt's error when the project has no
// runbook.LegacyFile.
var ErrNoLegacyRunbook = errors.New("no " + runbook.LegacyFile + " to adopt")

// Adopt splits the project's runbook.LegacyFile into pages under runbook.Dir.
// Each "##" section becomes a page; a "###" section about built-in alerts
// becomes an alert page bound to them, named alerts/<id>-notes so it sits
// beside the generated alerts/<id> page rather than replacing it. A section
// still word for word what forge scaffolded is left out: the generated pages
// say it, kept current. Adopt never overwrites a file and never changes or
// deletes the legacy file; deleting it is the team's call.
func Adopt(projectDir, project string, dryRun bool) (AdoptResult, error) {
	res := AdoptResult{Source: runbook.LegacyFile, Written: []AdoptedPage{}, Skipped: []AdoptSkip{}, DryRun: dryRun}
	src, err := os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(runbook.LegacyFile)))
	if errors.Is(err, fs.ErrNotExist) {
		return res, ErrNoLegacyRunbook
	}
	if err != nil {
		return res, err
	}
	baseline, err := templates.ProjectTemplates().Render("runbook.md.tmpl", struct{ Name string }{project})
	if err != nil {
		return res, fmt.Errorf("render runbook.md.tmpl: %w", err)
	}
	existing, _, err := runbook.LoadRepo(projectDir)
	if err != nil {
		return res, err
	}
	pages, skipped := Split(src, baseline, AlertIDsByName())
	res.Skipped = append(res.Skipped, skipped...)
	for _, sp := range pages {
		p := sp.Page
		rel := runbook.PathForName(p.Name)
		if have, ok := runbook.Find(existing, p.Name); ok && !have.Legacy {
			res.Skipped = append(res.Skipped, AdoptSkip{Section: sp.Section, Reason: fmt.Sprintf("a page named %s already exists (%s)", p.Name, have.Path)})
			continue
		}
		abs := filepath.Join(projectDir, filepath.FromSlash(rel))
		if _, err := os.Stat(abs); err == nil {
			res.Skipped = append(res.Skipped, AdoptSkip{Section: sp.Section, Reason: rel + " already exists"})
			continue
		}
		content, err := runbook.Marshal(p)
		if err != nil {
			return res, fmt.Errorf("section %q: %w", sp.Section, err)
		}
		if !dryRun {
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				return res, err
			}
			if err := atomicfile.WriteFile(abs, content, 0o644); err != nil {
				return res, err
			}
		}
		res.Written = append(res.Written, AdoptedPage{Name: p.Name, Path: rel, Kind: p.Kind, Binds: p.Binds})
	}
	return res, nil
}

// SplitPage is one page Split made, and the section it came from.
type SplitPage struct {
	Section string
	Page    runbook.Page
}

// AlertIDsByName maps every built-in alert's ID and rule names to its ID.
func AlertIDsByName() map[string]string {
	// An input every default applies to, so the catalog is all of them.
	all := obsdash.AlertInput{
		Services:         []obsdash.AlertService{{Name: "s", RPCService: "s.v1.S"}},
		FrontendServices: []string{"f"},
		TelemetryTargets: []obsdash.AlertTelemetryTarget{{Service: "t", Scrapes: true, Checks: true}},
		Crons:            []obsdash.AlertCron{{Name: "c", Workloads: []string{"c"}}},
		Remediation:      true,
		Heartbeats:       []obsdash.AlertHeartbeat{{Name: "h"}},
	}
	out := map[string]string{}
	for _, d := range obsdash.AlertDefaults(all).Defaults {
		out[d.ID] = d.ID
		out[d.Alert] = d.ID
		for _, n := range d.AlertNames {
			out[n] = d.ID
		}
	}
	return out
}

// section is one unit of a legacy runbook: the preamble, a "##" section's
// own text, or one of its "###" sections.
type section struct {
	h2, h3 string
	body   string
}

func (s section) key() string { return s.h2 + "\x00" + s.h3 }

func (s section) label() string {
	switch {
	case s.h2 == "" && s.h3 == "":
		return "(introduction)"
	case s.h3 == "":
		return s.h2
	}
	return s.h2 + " / " + s.h3
}

// Split turns a legacy runbook into pages. baseline is what forge scaffolded
// (runbook.md.tmpl for this project): a section equal to its counterpart
// there, ignoring blank lines and indentation, is skipped. alertIDs maps an
// alert's rule name or ID to its ID (AlertIDsByName).
func Split(src, baseline []byte, alertIDs map[string]string) ([]SplitPage, []AdoptSkip) {
	base := map[string]string{}
	_, baseSections := sections(baseline)
	for _, s := range baseSections {
		base[s.key()] = normalize(s.body)
	}
	title, secs := sections(src)

	var (
		pages   []SplitPage
		skipped []AdoptSkip
		// rest gathers a "##" section's text that is not an alert page.
		rest  = map[string]*strings.Builder{}
		order []string
	)
	for _, s := range secs {
		if strings.TrimSpace(s.body) == "" && s.h3 == "" {
			continue
		}
		if b, ok := base[s.key()]; ok && b == normalize(s.body) {
			skipped = append(skipped, AdoptSkip{Section: s.label(), Reason: "unchanged from what forge scaffolded; the generated pages say it"})
			continue
		}
		if s.h3 != "" {
			if ids := alertIDsIn(s.h3, alertIDs); len(ids) > 0 {
				pages = append(pages, SplitPage{Section: s.label(), Page: runbook.Page{
					Name:        "alerts/" + ids[0] + "-notes",
					Description: truncate("Team notes on " + stripCode(s.h3) + ", from " + runbook.LegacyFile + "."),
					Kind:        runbook.KindAlert,
					Binds:       runbook.Binds{Alerts: ids},
					Links:       []string{"alerts/" + ids[0]},
					Body:        "# " + s.h3 + "\n\n" + adoptedFrom() + strings.TrimSpace(s.body) + "\n",
				}})
				continue
			}
		}
		key := s.h2
		if _, ok := rest[key]; !ok {
			rest[key] = &strings.Builder{}
			order = append(order, key)
		}
		if s.h3 != "" {
			fmt.Fprintf(rest[key], "## %s\n\n", s.h3)
		}
		if body := strings.TrimSpace(s.body); body != "" {
			rest[key].WriteString(body + "\n\n")
		}
	}
	for _, h2 := range order {
		body := strings.TrimSpace(rest[h2].String())
		if body == "" {
			continue
		}
		heading, name := h2, slug(stripCode(h2))
		if h2 == "" {
			heading, name = title, "overview"
			if heading == "" {
				heading = "Overview"
			}
		}
		if name == "" || !runbook.ValidName(name) {
			skipped = append(skipped, AdoptSkip{Section: heading, Reason: "its heading does not make a page name"})
			continue
		}
		pages = append(pages, SplitPage{Section: heading, Page: runbook.Page{
			Name:        name,
			Description: truncate(stripCode(heading) + ", from " + runbook.LegacyFile + "."),
			Kind:        runbook.KindPage,
			Body:        "# " + heading + "\n\n" + adoptedFrom() + body + "\n",
		}})
	}
	return pages, skipped
}

func adoptedFrom() string {
	return "_Adopted from `" + runbook.LegacyFile + "` by `forge runbook adopt`._\n\n"
}

// sections splits markdown into its title (the first "#" heading) and its
// units, ignoring headings inside fenced code blocks.
func sections(src []byte) (string, []section) {
	var (
		title string
		out   []section
		cur   section
		body  strings.Builder
		fence bool
	)
	flush := func() {
		cur.body = body.String()
		out = append(out, cur)
		body.Reset()
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = !fence
		}
		if !fence {
			switch {
			case strings.HasPrefix(line, "# ") && title == "" && cur.h2 == "":
				title = strings.TrimSpace(line[2:])
				continue
			case strings.HasPrefix(line, "## "):
				flush()
				cur = section{h2: strings.TrimSpace(line[3:])}
				continue
			case strings.HasPrefix(line, "### "):
				flush()
				cur = section{h2: cur.h2, h3: strings.TrimSpace(line[4:])}
				continue
			}
		}
		body.WriteString(line + "\n")
	}
	flush()
	return title, out
}

// normalize compares section text ignoring blank lines and indentation.
func normalize(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

var (
	backticked = regexp.MustCompile("`([^`]+)`")
	alertWord  = regexp.MustCompile(`[A-Za-z][A-Za-z0-9-]*`)
)

// alertIDsIn are the built-in alert IDs a heading names, by ID in backticks
// or by rule name, in order.
func alertIDsIn(heading string, alertIDs map[string]string) []string {
	var out []string
	for _, m := range backticked.FindAllStringSubmatch(heading, -1) {
		if id, ok := alertIDs[m[1]]; ok {
			out = appendUnique(out, id)
		}
	}
	for _, w := range alertWord.FindAllString(heading, -1) {
		if id, ok := alertIDs[w]; ok && w != strings.ToLower(w) {
			out = appendUnique(out, id)
		}
	}
	return out
}

func stripCode(s string) string { return strings.ReplaceAll(s, "`", "") }
