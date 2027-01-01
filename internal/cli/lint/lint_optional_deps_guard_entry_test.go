package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// entryFixture is a package whose Deps has optional deps of each kind the
// entry pass treats differently. The case supplies the constructor and the
// methods.
const entryFixture = `package fixture

import (
	"context"
	"log/slog"
	"time"

	"example.com/app/internal/limits"
	"example.com/other/remote"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

var (
	_ = context.Background
	_ = slog.Default
	_ = time.Now
	_ = svcerr.Wrap
)

type Store interface{ Load() error }

type Client struct{}

func (*Client) Do() {}

type Settings struct{ Max int }

type Mode string

type Lookup interface{ Find() error }

type Deps struct {
	// forge:optional-dep
	Store Store
	// forge:optional-dep
	Now func() time.Time
	// forge:optional-dep
	Settings Settings
	// forge:optional-dep
	Mode Mode
	// forge:optional-dep
	Wait time.Duration
	// forge:optional-dep
	Local limits.Limits
	// forge:optional-dep
	LocalReader limits.Reader
	// forge:optional-dep
	LocalAlias limits.Alias
	// forge:optional-dep
	Remote remote.Config
	// forge:optional-dep
	Lookup Lookup
	// forge:optional-dep
	Clients map[string]*Client
}

type Service struct {
	deps Deps
	next *Service
}
`

const plainNew = `
func New(deps Deps) *Service { return &Service{deps: deps} }
`

// gated is an exported method that refuses a nil Store, then calls load.
const gated = `
func (s *Service) Get() error {
	if s.deps.Store == nil {
		return notConfigured("no database")
	}
	return s.load()
}

func notConfigured(why string) error { return svcerr.Wrap(svcerr.Unavailable(why)) }
`

const load = `
func (s *Service) load() error { return s.deps.Store.Load() }
`

// entryFindings runs the guard over the fixture plus src, as
// "Method.Field" sorted.
func entryFindings(t *testing.T, src string) []string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/app\n")
	write("internal/limits/limits.go", `package limits

import "example.com/other/remote"

type Limits struct{ Max int }

type Reader interface{ Read() int }

type Alias = remote.Config
`)
	write("internal/handlers/fixture/service.go", entryFixture)
	write("internal/handlers/fixture/handlers.go", `package fixture

import (
	"log/slog"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

var (
	_ = slog.Default
	_ = time.Now
	_ = svcerr.Wrap
)
`+src)
	// A test may call anything on a zero Service; it counts neither way.
	write("internal/handlers/fixture/handlers_test.go", `package fixture

func useDirectly(s *Service) { _ = s.load(); f := s.load; _ = f }
`)
	found, err := collectOptionalDepsGuardFindings(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range found {
		got = append(got, f.Method+"."+f.Field)
	}
	slices.Sort(got)
	return got
}

type entryCase struct {
	name string
	src  string
	want []string // "Method.Field"; nil → no finding
}

func runEntryCases(t *testing.T, cases []entryCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := entryFindings(t, tc.src); !slices.Equal(got, tc.want) {
				t.Fatalf("findings = %v, want %v", got, tc.want)
			}
		})
	}
}

// A check every caller of an unexported method makes is credited to it; each
// near miss leaves one way in without the check.
func TestOptionalDepsGuard_CheckedByCallers(t *testing.T) {
	t.Parallel()
	unguarded := []string{"load.Store"}
	runEntryCases(t, []entryCase{
		{name: "every-caller-checks", src: plainNew + gated + load + `
func (s *Service) List() error {
	if s.deps.Store != nil {
		return s.load()
	}
	return nil
}
`},
		{name: "one-caller-does-not", src: plainNew + gated + load + `
func (s *Service) List() error { return s.load() }
`, want: unguarded},
		{name: "a-caller-checks-too-late", src: plainNew + gated + load + `
func (s *Service) List() error {
	err := s.load()
	if s.deps.Store == nil {
		return nil
	}
	return err
}
`, want: unguarded},
		{name: "a-caller-checks-another-field", src: plainNew + load + `
func (s *Service) Get() error {
	if s.deps.Lookup == nil {
		return nil
	}
	return s.load()
}
`, want: unguarded},
		{name: "a-caller-checks-one-branch", src: plainNew + load + `
func (s *Service) Get(strict bool) error {
	if strict {
		if s.deps.Store == nil {
			return nil
		}
	}
	return s.load()
}
`, want: unguarded},
		{name: "the-refusal-may-return-nil", src: plainNew + load + `
func (s *Service) Get() error {
	if err := s.gate(); err != nil {
		return err
	}
	return s.load()
}

func (s *Service) gate() error {
	if s.deps.Store == nil {
		return s.refuse(nil)
	}
	return nil
}

func (s *Service) refuse(err error) error { return svcerr.Wrap(err) }
`, want: unguarded},
		{name: "exported", src: plainNew + `
func (s *Service) Get() error {
	if s.deps.Store == nil {
		return nil
	}
	return s.Load()
}

func (s *Service) Load() error { return s.deps.Store.Load() }
`, want: []string{"Load.Store"}},
		{name: "no-caller", src: plainNew + load, want: unguarded},
		{name: "method-value", src: plainNew + gated + load + `
func (s *Service) Loader() func() error {
	if s.deps.Store == nil {
		return nil
	}
	return s.load
}
`, want: unguarded},
		{name: "passed-as-a-callback", src: plainNew + gated + load + `
func (s *Service) Every(run func(func() error)) {
	if s.deps.Store != nil {
		run(s.load)
	}
}
`, want: unguarded},
		{name: "method-expression", src: plainNew + gated + load + `
var loader = (*Service).load
`, want: unguarded},
		{name: "called-on-another-value", src: plainNew + gated + load + `
func (s *Service) Next() error {
	if s.deps.Store == nil {
		return nil
	}
	return s.next.load()
}
`, want: unguarded},
		{name: "called-from-a-func", src: plainNew + gated + load + `
func run(s *Service) error {
	if s.deps.Store == nil {
		return nil
	}
	return s.load()
}
`, want: unguarded},
		{name: "receiver-rebound", src: plainNew + load + `
func (s *Service) Get() error {
	if s.deps.Store == nil {
		return nil
	}
	s = s.next
	return s.load()
}
`, want: unguarded},
		{name: "satisfies-an-interface", src: plainNew + gated + load + `
type loader interface{ load() error }
`, want: unguarded},
		{name: "go-under-the-check", src: plainNew + load + `
func (s *Service) Start() {
	if s.deps.Store == nil {
		return
	}
	go s.load()
	defer s.load()
}
`},
		{name: "go-before-the-check", src: plainNew + load + `
func (s *Service) Start() {
	go s.load()
	if s.deps.Store == nil {
		return
	}
}
`, want: unguarded},
		{name: "defer-before-the-check", src: plainNew + load + `
func (s *Service) Start() {
	defer s.load()
	if s.deps.Store == nil {
		return
	}
}
`, want: unguarded},
		{name: "called-in-a-closure-under-the-check", src: plainNew + load + `
func (s *Service) Start(every func(func())) {
	if s.deps.Store == nil {
		return
	}
	every(func() { _ = s.load() })
}
`},
		{name: "field-set-back-to-nil", src: plainNew + gated + load + `
func (s *Service) Close() { s.deps.Store = nil }
`, want: unguarded},
		{name: "deps-replaced", src: plainNew + gated + load + `
func (s *Service) Reset(d Deps) { s.deps = d }
`, want: unguarded},
		{name: "chain", src: plainNew + gated + `
func (s *Service) load() error { return s.fetch() }

func (s *Service) fetch() error { return s.deps.Store.Load() }
`},
		{name: "chain-entered-below-the-gate", src: plainNew + gated + `
func (s *Service) load() error { return s.fetch() }

func (s *Service) fetch() error { return s.deps.Store.Load() }

func (s *Service) Peek() error { return s.fetch() }
`, want: []string{"fetch.Store"}},
		{name: "recursion", src: plainNew + gated + `
func (s *Service) load() error {
	_ = s.deps.Store.Load()
	return s.load()
}
`},
		{name: "mutual-recursion-entered-unchecked", src: plainNew + gated + `
func (s *Service) load() error { return s.fetch() }

func (s *Service) fetch() error {
	_ = s.deps.Store.Load()
	return s.load()
}

func (s *Service) Peek() error { return s.fetch() }
`, want: []string{"fetch.Store"}},
		{name: "called-from-a-cycle-nothing-enters", src: plainNew + gated + load + `
func (s *Service) spin() error {
	_ = s.load()
	return s.spin()
}
`, want: unguarded},
		{name: "recursion-nothing-enters", src: plainNew + `
func (s *Service) load() error {
	_ = s.deps.Store.Load()
	return s.load()
}
`, want: unguarded},
	})
}

// A chain is credited down to maxEntryDepth calls, and reported past it.
func TestOptionalDepsGuard_CallerDepthLimit(t *testing.T) {
	t.Parallel()
	chain := func(n int) string {
		var b strings.Builder
		b.WriteString(plainNew + gated)
		name := "load"
		for i := 2; i <= n; i++ {
			next := fmt.Sprintf("step%d", i)
			fmt.Fprintf(&b, "\nfunc (s *Service) %s() error { return s.%s() }\n", name, next)
			name = next
		}
		fmt.Fprintf(&b, "\nfunc (s *Service) %s() error { return s.deps.Store.Load() }\n", name)
		return b.String()
	}
	runEntryCases(t, []entryCase{
		{name: "at-the-limit", src: chain(maxEntryDepth)},
		{name: "past-the-limit", src: chain(maxEntryDepth + 1), want: []string{fmt.Sprintf("step%d.Store", maxEntryDepth+1)}},
	})
}

// What the one constructor settles holds in every method; each near miss
// leaves a Service whose Now may be nil.
func TestOptionalDepsGuard_SettledAtConstruction(t *testing.T) {
	t.Parallel()
	const tick = `
func (s *Service) Tick() time.Time { return s.deps.Now() }
`
	const defaulted = `
func New(deps Deps) *Service {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Service{deps: deps}
}
`
	unguarded := []string{"Tick.Now"}
	runEntryCases(t, []entryCase{
		{name: "defaulted", src: defaulted + tick},
		{name: "defaulted-unconditionally", src: `
func New(deps Deps) *Service {
	deps.Now = func() time.Time { return time.Time{} }
	return &Service{deps: deps}
}
` + tick},
		{name: "refused", src: `
func New(deps Deps) (*Service, error) {
	if deps.Now == nil {
		return nil, svcerr.Internal("Now is required")
	}
	return &Service{deps: deps}, nil
}
` + tick},
		{name: "defaulted-on-one-path", src: `
func New(deps Deps, test bool) *Service {
	if test {
		if deps.Now == nil {
			deps.Now = time.Now
		}
	}
	return &Service{deps: deps}
}
` + tick, want: unguarded},
		{name: "defaulted-in-a-loop-that-may-not-run", src: `
func New(deps Deps, n int) *Service {
	for i := 0; i < n; deps.Now = time.Now {
		i++
	}
	return &Service{deps: deps}
}
` + tick, want: unguarded},
		{name: "defaulted-after-storing", src: `
func New(deps Deps) *Service {
	s := &Service{deps: deps}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return s
}
` + tick, want: unguarded},
		{name: "default-from-a-call", src: `
func New(deps Deps) *Service {
	if deps.Now == nil {
		deps.Now = clock()
	}
	return &Service{deps: deps}
}

func clock() func() time.Time { return nil }
` + tick, want: unguarded},
		{name: "default-from-a-call-with-an-error", src: `
func New(deps Deps) *Service {
	if deps.Now == nil {
		deps.Now, _ = clock()
	}
	return &Service{deps: deps}
}

func clock() (func() time.Time, error) { return nil, nil }
` + tick, want: unguarded},
		{name: "default-from-a-shadowed-name", src: `
func New(deps Deps, clock func() time.Time) *Service {
	if deps.Now == nil {
		deps.Now = clock
	}
	return &Service{deps: deps}
}

func clock() time.Time { return time.Time{} }
` + tick, want: unguarded},
		{name: "defaults-another-deps", src: `
func New(deps, other Deps) *Service {
	if other.Now == nil {
		other.Now = time.Now
	}
	return &Service{deps: deps}
}
` + tick, want: unguarded},
		{name: "stores-a-copy", src: `
func New(deps Deps) *Service {
	raw := deps
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Service{deps: raw}
}
` + tick, want: unguarded},
		{name: "defaults-a-copy", src: `
func New(deps Deps) *Service {
	d := deps
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{deps: deps}
}
` + tick, want: unguarded},
		{name: "second-constructor", src: defaulted + tick + `
func NewBare(deps Deps) *Service { return &Service{deps: deps} }
`, want: unguarded},
		{name: "literal-without-deps", src: defaulted + tick + `
func Empty() *Service { return &Service{} }
`, want: unguarded},
		{name: "new-builtin", src: defaulted + tick + `
func Empty() *Service { return new(Service) }
`, want: unguarded},
		{name: "zero-var", src: defaulted + tick + `
var shared Service
`, want: unguarded},
		{name: "held-by-value", src: defaulted + tick + `
type pair struct{ a, b Service }
`, want: unguarded},
		{name: "interface-assertion", src: defaulted + tick + `
var _ interface{ Tick() time.Time } = (*Service)(nil)
`},
		{name: "converted-from-a-look-alike", src: defaulted + tick + `
type twin struct{ deps Deps; next *Service }
func From(t *twin) *Service { return (*Service)(t) }
`, want: unguarded},
		{name: "nil-shadowed-by-parameter", src: defaulted + tick + `
type twin struct{ deps Deps; next *Service }
func From(nil *twin) *Service { return (*Service)(nil) }
`, want: unguarded},
		{name: "nil-shadowed-by-local", src: defaulted + tick + `
type twin struct{ deps Deps; next *Service }
func From(t *twin) *Service { nil := t; return (*Service)((nil)) }
`, want: unguarded},
		{name: "nil-shadowed-by-package-var", src: defaulted + tick + `
type twin struct{ deps Deps; next *Service }
var nil *twin
func From() *Service { return (*Service)(nil) }
`, want: unguarded},
		{name: "nil-shadowed-by-result", src: defaulted + tick + `
type twin struct{ deps Deps; next *Service }
func From(t *twin) (s *Service, nil *twin) { nil = t; return (*Service)(nil), nil }
`, want: unguarded},
		{name: "nil-shadowed-by-range", src: defaulted + tick + `
type twin struct{ deps Deps; next *Service }
func From(ts []*twin) *Service {
	for _, nil := range ts { return (*Service)(nil) }
	panic("empty")
}
`, want: unguarded},
		{name: "nil-shadowed-in-closure", src: defaulted + tick + `
type twin struct{ deps Deps; next *Service }
func From(t *twin) *Service {
	return func(nil *twin) *Service { return (*Service)(nil) }(t)
}
`, want: unguarded},
		{name: "elided-literal", src: defaulted + tick + `
var all = []*Service{{}}
`, want: unguarded},
		{name: "set-back-to-nil", src: defaulted + tick + `
func (s *Service) Stop() { s.deps.Now = nil }
`, want: unguarded},
		{name: "address-taken", src: defaulted + tick + `
func (s *Service) Clock() *func() time.Time { return &s.deps.Now }
`, want: unguarded},
		{name: "reads-another-services-deps", src: defaulted + `
func (s *Service) Tick(o struct{ deps Deps }) time.Time { return o.deps.Now() }
`, want: unguarded},
	})
}

// An assignment to a field that only shares an optional dep's name leaves the
// dep settled; one that could reach a Deps does not.
func TestOptionalDepsGuard_SameFieldNameOnAnotherStruct(t *testing.T) {
	t.Parallel()
	const defaulted = `
func New(deps Deps) *Service {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Service{deps: deps}
}
func (s *Service) Tick() time.Time { return s.deps.Now() }

type stamp struct{ Now func() time.Time }
type embeds struct{ Deps }
type alias = Deps
type defined Deps
`
	unguarded := []string{"Tick.Now"}
	runEntryCases(t, []entryCase{
		{name: "literal-of-another-package", src: defaulted + `
func Answer(f func() time.Time) { out := &remote.Config{}; out.Now = f }
`},
		{name: "literal-of-this-package", src: defaulted + `
func Answer(f func() time.Time) { out := stamp{}; out.Now = f }
`},
		{name: "declared", src: defaulted + `
func Answer(f func() time.Time) { var out remote.Config; out.Now = f }
`},
		{name: "param", src: defaulted + `
func Answer(out *stamp, f func() time.Time) { out.Now = f }
`},
		{name: "address", src: defaulted + `
func Answer(out *stamp) *func() time.Time { return &out.Now }
`},
		{name: "a-deps-literal", src: defaulted + `
func Answer(f func() time.Time) Deps { out := Deps{}; out.Now = f; return out }
`, want: unguarded},
		{name: "a-deps-pointer", src: defaulted + `
func Answer(out *Deps, f func() time.Time) { out.Now = f }
`, want: unguarded},
		{name: "embeds-deps", src: defaulted + `
func Answer(out *embeds, f func() time.Time) { out.Now = f }
`, want: unguarded},
		{name: "alias-of-deps", src: defaulted + `
func Answer(out *alias, f func() time.Time) { out.Now = f }
`, want: unguarded},
		{name: "defined-from-deps", src: defaulted + `
func Answer(out *defined, f func() time.Time) { out.Now = f }
`, want: unguarded},
		{name: "type-not-written", src: defaulted + `
func (s *Service) Answer(f func() time.Time) { out := pick(s); out.Now = f }
func pick(s *Service) *Deps { return &s.deps }
`, want: unguarded},
		{name: "rebound-to-the-deps", src: defaulted + `
func (s *Service) Answer(f func() time.Time) {
	out := &stamp{}
	out.Now = f
	{
		out := s.held()
		out.Now = f
	}
}
func (s *Service) held() *Deps { return nil }
`, want: unguarded},
		{name: "rebound-in-a-closure", src: defaulted + `
func (s *Service) Answer(out *stamp, f func() time.Time) {
	func(out *Deps) { out.Now = f }(nil)
	out.Now = f
}
`, want: unguarded},
		{name: "a-local-type-shadows-it", src: defaulted + `
func Answer(d *Deps, f func() time.Time) {
	type stamp = Deps
	var out *stamp = d
	out.Now = f
}
`, want: unguarded},
		{name: "a-package-var", src: defaulted + `
var shared = &Deps{}
func Answer(f func() time.Time) { shared.Now = f }
`, want: unguarded},
		{name: "package-var-shadowed-in-nested-block", src: defaulted + `
var out *Deps
func (d *Deps) Publish() { out = d }
func Reset() {
	out.Now = nil
	{ out := stamp{}; _ = out }
}
`, want: unguarded},
		{name: "package-var-shadowed-in-closure", src: defaulted + `
var out *Deps
func (d *Deps) Publish() { out = d }
func Reset() {
	func(out stamp) { _ = out }(stamp{})
	out.Now = nil
}
`, want: unguarded},
		{name: "package-var-address-with-shadow", src: defaulted + `
var out *Deps
func (d *Deps) Publish() { out = d }
func Clock() *func() time.Time {
	{ var out stamp; _ = out }
	return &out.Now
}
`, want: unguarded},
		{name: "package-var-range-with-shadow", src: defaulted + `
var out *Deps
func (d *Deps) Publish() { out = d }
func Reset(clocks []func() time.Time) {
	{ out := stamp{}; _ = out }
	for _, out.Now = range clocks {}
}
`, want: unguarded},
	})
}

func TestOptionalDepsGuard_DeclaredDepsCopy(t *testing.T) {
	t.Parallel()
	for _, declaration := range []string{"var d = deps", "var d Deps = (deps)", "var unused, d = 0, deps"} {
		t.Run(declaration, func(t *testing.T) {
			src := `
func New(deps Deps) *Service {
	` + declaration + `
	if d.Now == nil { d.Now = time.Now }
	return &Service{deps: deps}
}
func (s *Service) Tick() time.Time { return s.deps.Now() }
`
			if got := entryFindings(t, src); !slices.Equal(got, []string{"Tick.Now"}) {
				t.Fatalf("findings = %v, want Tick.Now", got)
			}
		})
	}
}

func TestOptionalDepsGuard_MapEntryFacts(t *testing.T) {
	t.Parallel()
	const defaultMap = `
func New(deps Deps) *Service {
	if deps.Clients == nil { deps.Clients = map[string]*Client{} }
	return &Service{deps: deps}
}
`
	const caller = `
func (s *Service) Get() {
	if s.deps.Clients != nil { s.use() }
}
`
	const deref = `
func (s *Service) use() { s.deps.Clients["missing"].Do() }
`
	const write = `
func (s *Service) use() { s.deps.Clients["key"] = &Client{} }
`
	runEntryCases(t, []entryCase{
		{name: "constructor-empty-map", src: defaultMap + deref, want: []string{"use.Clients"}},
		{name: "caller-map-check", src: plainNew + caller + deref, want: []string{"use.Clients"}},
		{name: "constructor-map-write", src: defaultMap + write},
		{name: "caller-map-write", src: plainNew + caller + write},
		{name: "allocation-through-call-chain", src: plainNew + caller + `
func (s *Service) use() { s.write(); s.deref() }
func (s *Service) write() { s.deps.Clients["key"] = &Client{} }
func (s *Service) deref() { s.deps.Clients["missing"].Do() }
`, want: []string{"deref.Clients"}},
		{name: "map-reset", src: defaultMap + write + `
func (s *Service) Reset() { s.deps.Clients = nil }
`, want: []string{"use.Clients"}},
		{name: "element-checked-in-method", src: defaultMap + `
func (s *Service) use() {
	c := s.deps.Clients["missing"]
	if c != nil { c.Do() }
}
`},
	})
}

// A field whose type is known to have no nil is never a nil deref; one the
// walker cannot see into still is.
func TestOptionalDepsGuard_ValueTypes(t *testing.T) {
	t.Parallel()
	runEntryCases(t, []entryCase{
		{name: "values", src: plainNew + `
func (s *Service) Values() (int, string, float64, int) {
	return s.deps.Settings.Max, s.deps.Mode.String(), s.deps.Wait.Seconds(), s.deps.Local.Max
}

func (m Mode) String() string { return string(m) }
`},
		{name: "interfaces-and-types-out-of-sight", src: plainNew + `
func (s *Service) Nilable() {
	_ = s.deps.Lookup.Find()
	_ = s.deps.LocalReader.Read()
	_ = s.deps.LocalAlias.Max
	_ = s.deps.Remote.Max
}
`, want: []string{"Nilable.LocalAlias", "Nilable.LocalReader", "Nilable.Lookup", "Nilable.Remote"}},
	})
}

// A file that does not parse may hold an unchecked caller, so nothing is
// credited in its package.
func TestOptionalDepsGuard_UnparsedFileCreditsNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pkg := filepath.Join(dir, "internal", "handlers", "fixture")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"service.go":  entryFixture,
		"handlers.go": "package fixture\n\nimport \"github.com/reliant-labs/forge/pkg/svcerr\"\n" + plainNew + gated + load,
		"broken.go":   "package fixture\n\nfunc (s *Service) Peek() error { return s.load(\n",
	} {
		if err := os.WriteFile(filepath.Join(pkg, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	found, err := collectOptionalDepsGuardFindings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Method != "load" {
		t.Fatalf("findings = %+v, want load's Store", found)
	}
}
