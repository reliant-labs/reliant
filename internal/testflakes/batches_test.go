package testflakes

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// wideChange is a selection like reliant#3723's: many packages whose names
// together pass one -run argument, one of them past it on its own.
func wideChange() ChangedTests {
	var c ChangedTests
	for p := range 17 {
		var names []string
		n := 12
		if p == 3 {
			n = 400 // ~12 KiB of names alone: split
		}
		for i := range n {
			names = append(names, fmt.Sprintf("TestPackage%02d_SomethingFairlyDescriptive_%03d", p, i))
		}
		c.Packages = append(c.Packages, ChangedPackage{Rel: fmt.Sprintf("internal/p%02d", p), Names: names})
	}
	return c
}

// Every selected (package, test) pair runs in an invocation of that package
// whose -run selects it; no -run passes the bound, and none selects every test.
func TestBatchesRunEverySelectedTestAndNeverEveryTest(t *testing.T) {
	c := wideChange()
	if c.RunRegex() != "^(Test|Fuzz)" {
		t.Fatal("the fixture must not fit one -run argument")
	}
	batches := c.Batches(0)
	if len(batches) < 3 {
		t.Fatalf("batches = %d, want the selection split", len(batches))
	}
	for _, b := range batches {
		if len(b.Run) > MaxRunBytes {
			t.Errorf("a -run of %d bytes", len(b.Run))
		}
		if b.Run == "^(Test|Fuzz)" || !strings.HasSuffix(b.Run, ")$") {
			t.Errorf("run = %.40s…, want the selected names only", b.Run)
		}
		if len(b.Packages) != len(slices.Compact(slices.Clone(b.Packages))) {
			t.Errorf("a package twice in one invocation: %v", b.Packages)
		}
	}
	for _, p := range c.Packages {
		for _, name := range p.Names {
			found := false
			for _, b := range batches {
				if slices.Contains(b.Packages, "./"+p.Rel) && regexp.MustCompile(b.Run).MatchString(name) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s of %s runs in no invocation of its package", name, p.Rel)
			}
		}
	}
	// The package too large for one argument is split, alone in each part.
	parts := 0
	for _, b := range batches {
		if slices.Contains(b.Packages, "./internal/p03") {
			parts++
		}
	}
	if parts < 2 {
		t.Errorf("internal/p03 ran in %d invocation(s), want it split", parts)
	}
}

// A selection that fits is one invocation, as it always was.
func TestBatchesSmallSelectionIsOneInvocation(t *testing.T) {
	c := ChangedTests{Packages: []ChangedPackage{{Rel: ".", Names: []string{"TestRoot"}}, {Rel: "internal/a", Names: []string{"TestNew", "FuzzParse"}}}}
	b := c.Batches(0)
	if len(b) != 1 || b[0].Run != c.RunRegex() || strings.Join(b[0].Packages, " ") != "./. ./internal/a" {
		t.Fatalf("batches = %+v", b)
	}
}

// A package whose TestMain changed runs whole: the Whole packages share one
// invocation selecting every Test and Fuzz, however many names they have,
// and the other packages are still batched by name and never run whole.
func TestBatchesRunAWholePackageInOneInvocation(t *testing.T) {
	c := wideChange()
	for i := range c.Packages {
		if p := c.Packages[i].Rel; p == "internal/p03" || p == "internal/p07" {
			c.Packages[i].Whole = true
		}
	}
	batches := c.Batches(0)
	var whole []Batch
	for _, b := range batches {
		if b.Whole {
			whole = append(whole, b)
			continue
		}
		if b.Run == WholeRun || slices.Contains(b.Packages, "./internal/p03") || slices.Contains(b.Packages, "./internal/p07") {
			t.Errorf("a by-name batch runs whole or holds a Whole package: %v %.40s", b.Packages, b.Run)
		}
	}
	if len(whole) != 1 || whole[0].Run != WholeRun || strings.Join(whole[0].Packages, " ") != "./internal/p03 ./internal/p07" {
		t.Fatalf("whole batches = %+v", whole)
	}
	if len(whole[0].Names) != 400+12 {
		t.Errorf("the whole batch lists %d names, want every one of its packages' 412", len(whole[0].Names))
	}
	// p03 alone needed several by-name invocations; whole, it is in one.
	in := 0
	for _, b := range batches {
		if slices.Contains(b.Packages, "./internal/p03") {
			in++
		}
	}
	if in != 1 {
		t.Errorf("internal/p03 is in %d invocations, want 1", in)
	}
	// Every Test and Fuzz name matches WholeRun; TestMain is never matched by -run.
	re := regexp.MustCompile(WholeRun)
	for _, n := range []string{"Test", "TestX", "Test_x", "FuzzParse"} {
		if !re.MatchString(n) {
			t.Errorf("WholeRun misses %s", n)
		}
	}
	if re.MatchString("ExampleX") || re.MatchString("BenchmarkX") {
		t.Error("WholeRun selects an example or a benchmark")
	}
}

// A TestMain edit runs its package whole, in one invocation with three times
// the budget, beside the by-name invocation of a package whose test was
// added; the listing names the whole package in one line, not every test.
func TestGateRunsATestMainPackageWhole(t *testing.T) {
	var a strings.Builder
	a.WriteString("package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) {\n\tos.Exit(m.Run())\n}\n") // 1-10
	for i := range 300 {
		fmt.Fprintf(&a, "\nfunc TestA_ALongDescriptiveNameForTheSplit_%03d(t *testing.T) {}\n", i)
	}
	files := map[string]string{
		"internal/a/a_test.go": a.String(),
		"internal/b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestNewB(t *testing.T) {}\n",
	}
	root := newModule(t, files)
	git := fakeGit(root, "internal/a/a_test.go\ninternal/b/b_test.go", map[string]string{
		"internal/a/a_test.go": "@@ -9 +9 @@ func TestMain(m *testing.M) {\n-\tm.Run()\n+\tos.Exit(m.Run())\n",
		"internal/b/b_test.go": "+func TestNewB(t *testing.T) {}\n",
	})
	r := &fakeRunner{script: func(argv []string) (string, int) { return ev("pass", testModule+"/internal/a", "", ""), 0 }}
	o, out := gateOpts(t, root, r, git, listOf(root, "internal/a", "internal/b"))
	res := Gate(context.Background(), o)
	if res.ExitCode != GatePassed {
		t.Fatalf("exit = %d (%s)\n%s", res.ExitCode, res.Message, out)
	}
	if len(r.calls) != 2 {
		t.Fatalf("invocations = %d, want b by name and a whole: %q", len(r.calls), r.calls)
	}
	byName, whole := r.calls[0], r.calls[1]
	if argAfter(byName, "-run") != "^(TestNewB)$" || argAfter(byName, "-timeout") != "10m" || byName[len(byName)-1] != "./internal/b" {
		t.Errorf("by-name invocation = %q", byName)
	}
	if argAfter(whole, "-run") != WholeRun || argAfter(whole, "-timeout") != WholeTimeout || whole[len(whole)-1] != "./internal/a" || argAfter(whole, "-short") != "-count=3" {
		t.Errorf("whole invocation = %q", whole)
	}
	if !strings.Contains(out.String(), "every test of ./internal/a (300; its TestMain changed)") ||
		strings.Contains(out.String(), "TestA_ALongDescriptiveNameForTheSplit_000") ||
		strings.Contains(out.String(), "go test invocations") {
		t.Errorf("listing:\n%s", out)
	}
}

// The gate runs one invocation per batch; one failing fails the gate, and the
// reproduce line names only the failing invocation.
func TestGateSplitsALargeSelectionAcrossInvocations(t *testing.T) {
	files := map[string]string{}
	git := map[string]string{}
	var changed []string
	for _, pkg := range []string{"a", "b"} {
		n := 5
		if pkg == "a" {
			n = 300
		}
		var src, diff strings.Builder
		src.WriteString("package " + pkg + "\n\nimport \"testing\"\n")
		for i := range n {
			name := fmt.Sprintf("Test%s_ALongDescriptiveNameForTheSplit_%03d", strings.ToUpper(pkg), i)
			fmt.Fprintf(&src, "\nfunc %s(t *testing.T) {}\n", name)
			fmt.Fprintf(&diff, "+func %s(t *testing.T) {}\n", name)
		}
		rel := "internal/" + pkg + "/" + pkg + "_test.go"
		files[rel], git[rel] = src.String(), diff.String()
		changed = append(changed, rel)
	}
	root := newModule(t, files)
	r := &fakeRunner{script: func(argv []string) (string, int) {
		if slices.Contains(argv, "./internal/b") {
			return ev("fail", testModule+"/internal/b", "", ""), 1
		}
		return ev("pass", testModule+"/internal/a", "", ""), 0
	}}
	o, out := gateOpts(t, root, r, fakeGit(root, strings.Join(changed, "\n"), git), listOf(root, "internal/a", "internal/b"))
	res := Gate(context.Background(), o)
	if len(r.calls) < 2 || len(res.Argvs) != len(r.calls) || !slices.Equal(res.Argv, r.calls[0]) {
		t.Fatalf("invocations = %d, argvs = %d\n%s", len(r.calls), len(res.Argvs), out)
	}
	for _, argv := range r.calls {
		if run := argAfter(argv, "-run"); len(run) > MaxRunBytes || run == "^(Test|Fuzz)" {
			t.Errorf("-run = %.40s… (%d bytes)", run, len(run))
		}
		if argAfter(argv, "-timeout") != "10m" {
			t.Errorf("each invocation keeps its own budget: %v", argv[:8])
		}
	}
	if res.ExitCode != GateFailed {
		t.Fatalf("exit = %d (%s)", res.ExitCode, res.Message)
	}
	// internal/b shares the last invocation with the tail of a's names; the
	// passing first invocation (a's first names) is not in the reproduce line.
	if !strings.Contains(res.Message, "./internal/b") || strings.Contains(res.Message, "TestA_ALongDescriptiveNameForTheSplit_000") {
		t.Errorf("reproduce names only the failing invocation: %.300s", res.Message)
	}
	if !strings.Contains(out.String(), "go test invocations") {
		t.Errorf("the split is said: %s", out)
	}
}
