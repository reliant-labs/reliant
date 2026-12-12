package vulnpatch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/internal/vulnscan"
)

// fakeSwiftTags answers from a map of "<location>@<tag>" to commit.
type fakeSwiftTags struct {
	mu      sync.Mutex
	commits map[string]string
	calls   []string
}

func (f *fakeSwiftTags) CommitOf(_ context.Context, location, tag string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, location+"@"+tag)
	if sha, ok := f.commits[location+"@"+tag]; ok {
		return sha, nil
	}
	return "", fmt.Errorf("%w: refs/tags/%s", ErrTagNotFound, tag)
}

const nioURL = "https://github.com/apple/swift-nio.git"

func nioTags() *fakeSwiftTags {
	return &fakeSwiftTags{commits: map[string]string{nioURL + "@2.29.1": sha("e"), nioURL + "@2.100.0": sha("f")}}
}

func swiftFinding(id, name, version string, fixed ...string) vulnscan.Finding {
	return vulnscan.Finding{
		ID: id, Severity: vulnscan.SeverityHigh, FixState: vulnscan.FixStateFixed, FixedIn: fixed,
		Package: vulnscan.Package{Name: name, Version: version, Type: "swift", PURL: "pkg:swift/github.com/apple/" + name + "@" + version},
	}
}

// Xcode's own formatting (" : "), as Xcode writes a format-2 file.
const xcodeResolved = `{
  "pins" : [
    {
      "identity" : "swift-log",
      "kind" : "remoteSourceControl",
      "location" : "https://github.com/apple/swift-log.git",
      "state" : {
        "revision" : "` + "1111111111111111111111111111111111111111" + `",
        "version" : "1.5.3"
      }
    },
    {
      "identity" : "swift-nio",
      "kind" : "remoteSourceControl",
      "location" : "https://github.com/apple/swift-nio.git",
      "state" : {
        "revision" : "` + "2222222222222222222222222222222222222222" + `",
        "version" : "2.29.0"
      }
    }
  ],
  "version" : 2
}
`

const xcodePath = "ios/App.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved"

// patchXcode supplies plutil's parsed project with a requirement admitting the fix.
func patchXcode(t *testing.T, root string, findings []vulnscan.Finding, tags SwiftTags) (Document, *fakeRunner) {
	t.Helper()
	fr := &fakeRunner{root: root}
	p, err := NewPlan(root, findings, Options{Swift: tags})
	if err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, c vulnscan.Command) error {
		if err := fr.run(ctx, c); err != nil {
			return err
		}
		if c.Path != "plutil" {
			return fmt.Errorf("unexpected command %s", c.Path)
		}
		_, err := fmt.Fprint(c.Stdout, `{"objects":{"NIO":{"isa":"XCRemoteSwiftPackageReference","repositoryURL":"`+nioURL+`","requirement":{"kind":"upToNextMajorVersion","minimumVersion":"2.29.0"}}}}`)
		return err
	}
	if err := p.Apply(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	return p.Document("prod", "v1.0.0", false), fr
}

func TestSwiftXcodePinRewrittenInPlace(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{xcodePath: xcodeResolved})
	tags := nioTags()
	doc, fr := patchXcode(t, root, []vulnscan.Finding{
		swiftFinding("GHSA-7fj7-39wj-c64f", "swift-nio", "2.29.0", "2.29.1"),
	}, tags)
	wantCmds(t, fr, "ios/App.xcodeproj: plutil -convert json -o - "+filepath.Join(root, "ios/App.xcodeproj/project.pbxproj"))
	if doc.ExitCode != ExitOK || doc.Summary.Bumped != 1 || !doc.Changed {
		t.Fatalf("exit %d summary %+v: %+v", doc.ExitCode, doc.Summary, doc.Findings)
	}
	want := strings.Replace(strings.Replace(xcodeResolved, "2222222222222222222222222222222222222222", sha("e"), 1), `"version" : "2.29.0"`, `"version" : "2.29.1"`, 1)
	if got := readFile(t, root, xcodePath); got != want {
		t.Errorf("Package.resolved =\n%s\nwant\n%s", got, want)
	}
	r := doc.Findings[0]
	if r.Ecosystem != EcosystemSwiftPM || r.Target != "2.29.1" || len(r.Manifests) != 1 || r.Manifests[0] != xcodePath {
		t.Errorf("result = %+v", r)
	}
	if b := doc.Bumps[0]; b.Package != "swift-nio" || b.From != "2.29.0" || b.To != "2.29.1" || len(b.Edits) != 1 || !strings.Contains(b.Edits[0], "tag 2.29.1") {
		t.Errorf("bump = %+v", b)
	}
}

// A tag spelled v1.2.3 is found, and the version written stays bare.
func TestSwiftVTagIsFound(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{xcodePath: xcodeResolved})
	tags := &fakeSwiftTags{commits: map[string]string{nioURL + "@v2.29.1": sha("9")}}
	doc, _ := patchXcode(t, root, []vulnscan.Finding{swiftFinding("GHSA-1", "swift-nio", "2.29.0", "2.29.1")}, tags)
	if doc.Summary.Bumped != 1 || !strings.Contains(readFile(t, root, xcodePath), `"version" : "2.29.1"`) || !strings.Contains(readFile(t, root, xcodePath), sha("9")) {
		t.Fatalf("summary %+v: %s", doc.Summary, readFile(t, root, xcodePath))
	}
}

// A tag the repository lacks fails the bump and leaves the file as it was.
func TestSwiftMissingTagFailsWithoutWriting(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{xcodePath: xcodeResolved})
	doc, _ := patchXcode(t, root, []vulnscan.Finding{swiftFinding("GHSA-1", "swift-nio", "2.29.0", "2.29.7")}, nioTags())
	if doc.Summary.Failed != 1 || !strings.Contains(doc.Findings[0].Reason, "has no tag 2.29.7 or v2.29.7") {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Findings)
	}
	if got := readFile(t, root, xcodePath); got != xcodeResolved {
		t.Errorf("the file changed: %s", got)
	}
}

func TestSwiftMajorOnlyFixIsSkipped(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{xcodePath: xcodeResolved})
	doc, _ := patch(t, root, []vulnscan.Finding{swiftFinding("GHSA-1", "swift-nio", "2.29.0", "3.0.1")}, Options{Swift: nioTags()}, nil, nil)
	if doc.Summary.Skipped != 1 || doc.Changed || !strings.Contains(doc.Findings[0].Reason, "major") {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Findings)
	}
}

func TestSwiftPinAtAnotherVersionIsNotTied(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{xcodePath: xcodeResolved})
	doc, _ := patch(t, root, []vulnscan.Finding{swiftFinding("GHSA-1", "swift-nio", "2.28.0", "2.29.1")}, Options{Swift: nioTags()}, nil, nil)
	if doc.Summary.Skipped != 1 || !strings.Contains(doc.Findings[0].Reason, "no Package.resolved in the tree pins swift-nio at 2.28.0") {
		t.Fatalf("%+v", doc.Findings)
	}
}

const spmResolvedV1 = `{
  "object": {
    "pins": [
      {
        "package": "swift-nio",
        "repositoryURL": "https://github.com/apple/swift-nio.git",
        "state": {
          "branch": null,
          "revision": "2222222222222222222222222222222222222222",
          "version": "2.29.0"
        }
      }
    ]
  },
  "version": 1
}
`

// swiftUpdater is a runner whose `swift package update` rewrites the pin to
// version, as SwiftPM would when Package.swift admits it.
func swiftUpdater(t *testing.T, root, version string) func(context.Context, vulnscan.Command) error {
	fr := &fakeRunner{root: root}
	return func(ctx context.Context, c vulnscan.Command) error {
		if err := fr.run(ctx, c); err != nil {
			return err
		}
		if c.Path != "swift" {
			return errors.New("unexpected " + c.Path)
		}
		p := filepath.Join(c.Dir, "Package.resolved")
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(p, []byte(strings.Replace(string(b), `"version": "2.29.0"`, `"version": "`+version+`"`, 1)), 0o644)
	}
}

func runSwiftPM(t *testing.T, resolvedTo string) (Document, string) {
	t.Helper()
	root := writeTree(t, map[string]string{"Package.swift": "// swift-tools-version:5.9\n", "Package.resolved": spmResolvedV1})
	p, err := NewPlan(root, []vulnscan.Finding{swiftFinding("GHSA-1", "swift-nio", "2.29.0", "2.29.1")}, Options{Swift: nioTags()})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Apply(context.Background(), swiftUpdater(t, root, resolvedTo)); err != nil {
		t.Fatal(err)
	}
	return p.Document("", "", false), root
}

// Beside a Package.swift, SwiftPM moves the pin; a newer version than the
// target, within the requirement, is SwiftPM's to choose.
func TestSwiftPMPackageUpdates(t *testing.T) {
	t.Parallel()
	doc, _ := runSwiftPM(t, "2.30.0")
	if doc.Summary.Bumped != 1 || doc.Bumps[0].Error != "" {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Bumps)
	}
	if got := strings.Join(doc.Bumps[0].Commands[0], " "); got != "swift package update swift-nio" {
		t.Errorf("command = %q", got)
	}
}

// A requirement that does not admit the fix fails the bump, naming it.
func TestSwiftPMRequirementBelowTheFixFails(t *testing.T) {
	t.Parallel()
	doc, _ := runSwiftPM(t, "2.29.0")
	if doc.Summary.Failed != 1 || !strings.Contains(doc.Findings[0].Reason, "Package.swift's requirement of swift-nio does not admit the fix") {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Findings)
	}
}

func TestSwiftIdentityAndRepoPath(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"https://github.com/apple/swift-nio.git": "swift-nio",
		"git@github.com:Apple/Swift-NIO.git":     "swift-nio",
		"https://github.com/apple/swift-log/":    "swift-log",
	} {
		if got := swiftIdentity(in); got != want {
			t.Errorf("swiftIdentity(%q) = %q, want %q", in, got, want)
		}
	}
	if got := swiftRepoPath("git@github.com:apple/swift-nio.git"); got != "github.com/apple/swift-nio" {
		t.Errorf("swiftRepoPath = %q", got)
	}
	// A purl that names the repository ties a pin whose identity differs.
	pin := swiftPin{identity: "nio", location: nioURL, version: "2.29.0"}
	if !pin.matches(vulnscan.Package{Name: "swift-nio", Version: "2.29.0", PURL: "pkg:swift/github.com/apple/swift-nio@2.29.0"}) {
		t.Error("purl did not tie the pin")
	}
}

func TestLiveSwiftTagsRefusesWhatItWillNotRead(t *testing.T) {
	t.Parallel()
	ran := false
	tags := LiveSwiftTags(func(context.Context, vulnscan.Command) error { ran = true; return nil })
	for _, loc := range []string{"http://github.com/a/b.git", "https://user:pw@github.com/a/b.git", "-oProxyCommand=x", "file:///etc"} {
		if _, err := tags.CommitOf(context.Background(), loc, "1.0.0"); !errors.Is(err, ErrTagNotFound) {
			t.Errorf("%q: %v", loc, err)
		}
	}
	if _, err := tags.CommitOf(context.Background(), nioURL, "--upload-pack=x"); !errors.Is(err, ErrTagNotFound) {
		t.Errorf("an option as a tag: %v", err)
	}
	if ran {
		t.Error("git ran for a refused location or tag")
	}
}
