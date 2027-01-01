package runbook

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Kind is what a page is about.
type Kind string

// The kinds, in the order an index lists them.
const (
	// KindAlert explains one alert (or a family of them): what it means and
	// how to diagnose it.
	KindAlert Kind = "alert"
	// KindService is about one service or frontend.
	KindService Kind = "service"
	// KindDependency is about something the project depends on: a database,
	// a queue, a third-party system an adapter calls.
	KindDependency Kind = "dependency"
	// KindPage is anything else: a procedure, a design note, a postmortem.
	KindPage Kind = "page"
)

// Kinds are the valid kinds, in index order.
func Kinds() []Kind { return []Kind{KindAlert, KindService, KindDependency, KindPage} }

// Valid reports whether k is one of Kinds.
func (k Kind) Valid() bool { return slices.Contains(Kinds(), k) }

// rank is k's position in Kinds, for sorting; an unknown kind sorts last.
func (k Kind) rank() int {
	if i := slices.Index(Kinds(), k); i >= 0 {
		return i
	}
	return len(Kinds())
}

// Store is where a page lives. Every page has exactly one owner.
type Store string

const (
	// StoreRepo is a page in the project's docs/runbooks/, reviewed by the PR
	// that merges it and shipped with each release.
	StoreRepo Store = "repo"
	// StoreHosted is a page in the control plane, with a revision history.
	StoreHosted Store = "hosted"
)

// Binds says when a page applies. Alerts, Services and Issues each select the
// page; Envs only narrows them, so a page that binds nothing but Envs is
// unbound.
type Binds struct {
	// Alerts are alert rule IDs or names: a built-in default's ID
	// ("error-rate"), its rule name ("ServiceErrorRateHigh") or a
	// forge.AlertRule's name.
	Alerts []string `json:"alerts,omitempty" yaml:"alerts,omitempty"`
	// Services are service.names, or a frontend's name.
	Services []string `json:"services,omitempty" yaml:"services,omitempty"`
	// Issues are issue IDs or fingerprints (a prefix of at least
	// MinIssuePrefix characters matches).
	Issues []string `json:"issues,omitempty" yaml:"issues,omitempty"`
	// Envs narrows the other keys to these envs; empty means every env.
	Envs []string `json:"envs,omitempty" yaml:"envs,omitempty"`
}

// Bound reports whether b selects the page for anything.
func (b Binds) Bound() bool { return len(b.Alerts)+len(b.Services)+len(b.Issues) > 0 }

// Page is one runbook page.
type Page struct {
	// Name is the page's identity: a slash path of lowercase segments
	// ("alerts/error-rate"), unique within the project across both stores.
	Name string `json:"name"`
	// Description is one line: what the index shows and what an agent reads
	// to decide whether to open the page.
	Description string `json:"description"`
	Kind        Kind   `json:"kind"`
	Binds       Binds  `json:"binds"`
	// Links are other pages' names, beside the [[name]] links in Body.
	Links []string `json:"links,omitempty"`
	// Body is the markdown after the frontmatter.
	Body string `json:"body,omitempty"`

	// Store is where the page lives.
	Store Store `json:"store"`
	// Path is a repo page's file, relative to the project root, with forward
	// slashes. Empty for a hosted page.
	Path string `json:"path,omitempty"`
	// Generated marks a repo page forge generate writes (a *_gen.md file).
	Generated bool `json:"generated,omitempty"`
	// Legacy marks the scaffolded docs/runbook.md that predates
	// docs/runbooks/, indexed as an unbound page named LegacyName.
	Legacy bool `json:"legacy,omitempty"`
}

// frontmatter is the YAML a page file starts with.
type frontmatter struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Kind        Kind     `yaml:"kind"`
	Binds       Binds    `yaml:"binds"`
	Links       []string `yaml:"links"`
}

// frontmatterKeys are the keys a page's frontmatter carries. Parse ignores
// any other key, so a page that uses a key a later format adds still reads in
// an older forge, as everything but that key; UnknownKeys names them, for a
// lint that catches a typo ("bind:").
var frontmatterKeys = []string{"name", "description", "kind", "binds", "links"}

// bindsKeys are the keys binds may carry.
var bindsKeys = []string{"alerts", "services", "issues", "envs"}

// reservedKeys are provenance a page must never claim for itself. They get
// their own message: the fix is not a spelling.
var reservedKeys = []string{"trust", "trusted", "reviewed", "review", "reviewed_by", "reviewer", "author", "authors", "source", "sources", "revision", "hash", "store"}

// MinIssuePrefix is the shortest issue ID or fingerprint prefix that matches
// a longer one, like a short git hash.
const MinIssuePrefix = 6

// MaxDescription bounds a description, in bytes.
const MaxDescription = 300

var nameSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// ValidName reports whether name is a valid page name: one or more segments
// joined by "/", each of lowercase letters, digits, '.', '_' and '-', not
// starting with a punctuation mark.
func ValidName(name string) bool {
	if name == "" || len(name) > 200 {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if !nameSegment.MatchString(seg) {
			return false
		}
	}
	return true
}

// ErrNoFrontmatter is returned by Parse for content that does not start with
// a "---" line.
var ErrNoFrontmatter = errors.New("no frontmatter: a page starts with a --- line, its YAML, and a closing --- line")

// Parse reads a page file: its frontmatter and body. It validates the page
// (Validate) and leaves Store, Path, Generated and Legacy to the caller. A
// missing kind is KindPage.
func Parse(content []byte) (Page, error) {
	fm, body, ok := splitFrontmatter(content)
	if !ok {
		return Page{}, ErrNoFrontmatter
	}
	if err := checkKeys(fm); err != nil {
		return Page{}, err
	}
	var f frontmatter
	if err := yaml.Unmarshal(fm, &f); err != nil {
		return Page{}, fmt.Errorf("frontmatter: %w", err)
	}
	p := Page{
		Name:        f.Name,
		Description: f.Description,
		Kind:        f.Kind,
		Binds:       f.Binds,
		Links:       f.Links,
		Body:        string(body),
	}
	if p.Kind == "" {
		p.Kind = KindPage
	}
	if err := p.Validate(); err != nil {
		return Page{}, err
	}
	return p, nil
}

// splitFrontmatter splits content into its frontmatter (without the ---
// lines) and the body after it. CRLF line ends are accepted.
func splitFrontmatter(content []byte) (fm, body []byte, ok bool) {
	content = bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
	content = bytes.TrimPrefix(content, []byte("\ufeff"))
	if !bytes.HasPrefix(content, []byte("---\n")) {
		return nil, nil, false
	}
	rest := content[len("---\n"):]
	for off := 0; off <= len(rest); {
		end := bytes.IndexByte(rest[off:], '\n')
		line := rest[off:]
		next := len(rest)
		if end >= 0 {
			line = rest[off : off+end]
			next = off + end + 1
		}
		if string(bytes.TrimRight(line, " \t")) == "---" {
			return rest[:off], bytes.TrimLeft(rest[next:], "\n"), true
		}
		if end < 0 {
			break
		}
		off = next
	}
	return nil, nil, false
}

// checkKeys refuses a frontmatter key reserved for provenance.
func checkKeys(fm []byte) error {
	top, _, err := frontmatterKeysOf(fm)
	if err != nil {
		return err
	}
	for _, k := range top {
		if slices.Contains(reservedKeys, strings.ToLower(k)) {
			return fmt.Errorf("frontmatter key %q: a page's trust state, author and sources are never frontmatter (a repo page is reviewed by its PR, a hosted page by a member)", k)
		}
	}
	return nil
}

// frontmatterKeysOf are the top-level keys of fm and the keys under binds,
// each sorted.
func frontmatterKeysOf(fm []byte) (top, binds []string, err error) {
	var raw map[string]any
	if err := yaml.Unmarshal(fm, &raw); err != nil {
		return nil, nil, fmt.Errorf("frontmatter: %w", err)
	}
	for k := range raw {
		top = append(top, k)
	}
	sort.Strings(top)
	if b, ok := raw["binds"].(map[string]any); ok {
		for k := range b {
			binds = append(binds, k)
		}
		sort.Strings(binds)
	}
	return top, binds, nil
}

// UnknownKeys names the frontmatter keys of a page file that are not part of
// the format ("bind", "binds.alert"), which Parse ignores. A file with no
// frontmatter has none.
func UnknownKeys(content []byte) ([]string, error) {
	fm, _, ok := splitFrontmatter(content)
	if !ok {
		return nil, nil
	}
	top, binds, err := frontmatterKeysOf(fm)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, k := range top {
		if !slices.Contains(frontmatterKeys, k) {
			out = append(out, k)
		}
	}
	for _, k := range binds {
		if !slices.Contains(bindsKeys, k) {
			out = append(out, "binds."+k)
		}
	}
	return out, nil
}

// Validate reports the first way p is not a valid page.
func (p Page) Validate() error {
	if p.Name == "" {
		return errors.New("name is required")
	}
	if !ValidName(p.Name) {
		return fmt.Errorf("name %q: a page name is a slash path of lowercase segments (letters, digits, '.', '_', '-'), like alerts/error-rate", p.Name)
	}
	if strings.TrimSpace(p.Description) == "" {
		return fmt.Errorf("page %s: description is required (one line)", p.Name)
	}
	if strings.ContainsAny(p.Description, "\r\n") {
		return fmt.Errorf("page %s: description is one line", p.Name)
	}
	if len(p.Description) > MaxDescription {
		return fmt.Errorf("page %s: description is %d bytes, over %d: keep it to one line", p.Name, len(p.Description), MaxDescription)
	}
	if !p.Kind.Valid() {
		return fmt.Errorf("page %s: kind %q is not one of %s", p.Name, p.Kind, kindList())
	}
	for _, b := range []struct {
		key  string
		vals []string
	}{{"alerts", p.Binds.Alerts}, {"services", p.Binds.Services}, {"issues", p.Binds.Issues}, {"envs", p.Binds.Envs}} {
		for _, v := range b.vals {
			if strings.TrimSpace(v) == "" || v != strings.TrimSpace(v) {
				return fmt.Errorf("page %s: binds.%s has an empty or space-padded value %q", p.Name, b.key, v)
			}
		}
	}
	for _, l := range p.Links {
		if !ValidName(l) {
			return fmt.Errorf("page %s: links has %q, which is not a page name", p.Name, l)
		}
	}
	return nil
}

func kindList() string {
	var s []string
	for _, k := range Kinds() {
		s = append(s, string(k))
	}
	return strings.Join(s, ", ")
}

// bodyLink matches a [[name]] link.
var bodyLink = regexp.MustCompile(`\[\[([^\[\]\n]+)\]\]`)

// BodyLinks are the page names body links to with [[name]], in order of first
// appearance. A [[...]] whose text is not a page name is not a link.
func BodyLinks(body string) []string {
	var out []string
	for _, m := range bodyLink.FindAllStringSubmatch(body, -1) {
		name := strings.TrimSpace(m[1])
		if ValidName(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// AllLinks are the page names p links to, frontmatter links first, then body
// links, each once. A link to a page that does not exist yet is allowed: it
// marks a page worth writing.
func (p Page) AllLinks() []string {
	out := slices.Clone(p.Links)
	for _, l := range BodyLinks(p.Body) {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// Marshal renders p as a page file: frontmatter, a blank line, then Body.
// Lists are written in flow style ([a, b]). Parse(Marshal(p)) gives p back,
// less its Store, Path, Generated and Legacy.
func Marshal(p Page) ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	doc := &yaml.Node{Kind: yaml.MappingNode}
	add := func(m *yaml.Node, key string, v *yaml.Node) {
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, v)
	}
	scalar := func(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: s} }
	list := func(vals []string) *yaml.Node {
		n := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, v := range vals {
			n.Content = append(n.Content, scalar(v))
		}
		return n
	}
	add(doc, "name", scalar(p.Name))
	add(doc, "description", scalar(p.Description))
	add(doc, "kind", scalar(string(p.Kind)))
	if p.Binds.Bound() || len(p.Binds.Envs) > 0 {
		binds := &yaml.Node{Kind: yaml.MappingNode}
		for _, kv := range []struct {
			key  string
			vals []string
		}{{"alerts", p.Binds.Alerts}, {"services", p.Binds.Services}, {"issues", p.Binds.Issues}, {"envs", p.Binds.Envs}} {
			if len(kv.vals) > 0 {
				add(binds, kv.key, list(kv.vals))
			}
		}
		add(doc, "binds", binds)
	}
	if len(p.Links) > 0 {
		add(doc, "links", list(p.Links))
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	out := make([]byte, 0, buf.Len()+len(p.Body)+16)
	out = append(out, "---\n"...)
	out = append(out, buf.Bytes()...)
	out = append(out, "---\n"...)
	if body := strings.TrimLeft(p.Body, "\n"); body != "" {
		out = append(out, '\n')
		out = append(out, body...)
		if !strings.HasSuffix(body, "\n") {
			out = append(out, '\n')
		}
	}
	return out, nil
}
