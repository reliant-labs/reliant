package vulnscan

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/ledgerfile"
	"github.com/reliant-labs/forge/pkg/release"
)

// testRelease puts one SBOM in a temp machine ledger and returns a release
// with that SBOM on "api" and none on "web".
func testRelease(t *testing.T) (*ledgerfile.Store, *release.Release) {
	t.Helper()
	store, err := ledgerfile.Open(t.TempDir(), "vulnscan-test")
	if err != nil {
		t.Fatal(err)
	}
	digest, err := store.PutSBOM([]byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	rel := &release.Release{
		Version: "v1.2.0",
		Artifacts: map[string]release.Artifact{
			"api": {Kind: "oci", SBOM: &release.SBOMRef{Digest: digest, Status: release.SBOMStatusOK, Source: release.SBOMSourceImage}},
			"web": {Kind: "oci", SBOM: &release.SBOMRef{Status: release.SBOMStatusUnavailable, Reason: "syft found no packages"}},
		},
	}
	return store, rel
}

func TestScanReleaseRescansOnRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	built := testNow.Add(-6 * time.Hour)
	db, g, _, _ := newTestDB(t, built, built)
	scanner := &Scanner{DB: db}
	store, rel := testRelease(t)

	local, err := db.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Never scanned: list scans it once and stores the result.
	rs, err := ScanRelease(ctx, store, scanner, local, rel, RescanIfNewer)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rescanned != 1 || g.scans.Load() != 1 {
		t.Fatalf("first read rescanned %d (grype scans %d), want 1", rs.Rescanned, g.scans.Load())
	}
	api, web := rs.Artifacts[0], rs.Artifacts[1]
	if api.Latest == nil || len(api.Latest.Findings) != 7 || web.Latest != nil || web.Reason != "no SBOM: syft found no packages" {
		t.Fatalf("artifacts = %+v / %+v", api, web)
	}
	rec, err := store.LatestFindings(api.SBOMDigest)
	if err != nil || rec == nil || !rec.DBBuiltAt.Equal(built) || rec.Scanner != "grype" || rec.ScannerVersion != "v0.122.1" || rec.DBSchema != "v6.1.10" {
		t.Fatalf("stored record = %+v, %v", rec, err)
	}

	// Same database: the stored scan is current, no rescan.
	rs, err = ScanRelease(ctx, store, scanner, local, rel, RescanIfNewer)
	if err != nil || rs.Rescanned != 0 || g.scans.Load() != 1 {
		t.Fatalf("second read rescanned %d (grype %d), %v", rs.Rescanned, g.scans.Load(), err)
	}

	// A newer local database: rescan on read, filed as a second scan.
	newer := testNow.Add(-time.Hour)
	g.setBuilt(newer)
	local.BuiltAt = newer
	rs, err = ScanRelease(ctx, store, scanner, local, rel, RescanIfNewer)
	if err != nil || rs.Rescanned != 1 {
		t.Fatalf("newer db: rescanned %d, %v", rs.Rescanned, err)
	}
	all, _ := store.ListFindings(api.SBOMDigest)
	if len(all) != 2 || len(rs.Artifacts[0].History) != 2 {
		t.Fatalf("stored scans = %d, history %d, want 2", len(all), len(rs.Artifacts[0].History))
	}

	// RescanNever, or no scanner: only what is stored.
	rs, err = ScanRelease(ctx, store, nil, Status{}, rel, RescanAlways)
	if err != nil || rs.Rescanned != 0 || rs.Artifacts[0].Latest == nil || !rs.Artifacts[0].Latest.DBBuiltAt.Equal(newer) {
		t.Fatalf("read-only = %+v, %v", rs, err)
	}
}

// A stale local database is never scanned with: the stored scan stands, and
// the document says it is stale.
func TestScanReleaseDoesNotRescanWithAStaleDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stale := testNow.Add(-7 * 24 * time.Hour)
	db, g, _, _ := newTestDB(t, stale, stale)
	store, rel := testRelease(t)
	local, _ := db.Status(ctx)
	rs, err := ScanRelease(ctx, store, &Scanner{DB: db}, local, rel, RescanIfNewer)
	if err != nil {
		t.Fatal(err)
	}
	if g.scans.Load() != 0 || rs.Artifacts[0].Latest != nil || rs.Artifacts[0].Reason != "never scanned" {
		t.Fatalf("stale db scanned (%d) or wrong reason %q", g.scans.Load(), rs.Artifacts[0].Reason)
	}
}

func TestScanOfRefusesAForeignBody(t *testing.T) {
	t.Parallel()
	if _, err := ScanOf(ledgerfile.FindingsRecord{SBOMDigest: "sha256:x", Body: json.RawMessage(`{"schema":"other/v1"}`)}); err == nil {
		t.Fatal("a body of another schema was read as a scan")
	}
}

// The vuln-list document, golden. FORGE_UPDATE_GOLDEN=1 rewrites it.
func TestBuildDocumentGolden(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/grype-sample.json")
	if err != nil {
		t.Fatal(err)
	}
	scan, err := ParseGrype(data, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	earlier := *scan
	earlier.ScannedAt = scan.ScannedAt.Add(-48 * time.Hour)
	earlier.Findings = scan.Findings[:1]
	gate := release.DefaultDeliveryPolicy().VulnGate
	gate.Mode = release.DeliveryEnforce
	gate.Exemptions = []release.ShapeVulnExempt{{ID: "CVE-2026-48779", Reason: "ws is only used by the dev server", Expires: "2026-12-31"}}

	in := DocumentInput{
		Env: "prod", Release: "v1.2.0", Gate: gate, Now: testNow,
		Artifacts: []ArtifactScan{
			{Artifact: "api", SBOMDigest: "sha256:aaaa", Latest: scan, History: []*Scan{&earlier, scan}},
			{Artifact: "worker", SBOMDigest: "sha256:bbbb", Latest: scan},
			{Artifact: "web", Reason: "no SBOM"},
		},
	}
	doc := BuildDocument(in)
	if doc.Gate.Verdict != VerdictBlock || len(doc.Gate.Blocking) != 1 || doc.Gate.Blocking[0] != "CVE-2026-4738" {
		t.Errorf("gate = %+v", doc.Gate)
	}
	if doc.Coverage.Artifacts != 3 || doc.Coverage.WithSBOM != 2 || doc.Coverage.Scanned != 2 {
		t.Errorf("coverage = %+v", doc.Coverage)
	}
	if len(doc.Findings) != 6 {
		t.Errorf("listed = %d, want 6 (the exempt ws finding hidden)", len(doc.Findings))
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // as forge vuln --json prints it
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	got := buf.Bytes()
	const golden = "testdata/vuln-list.golden.json"
	if os.Getenv("FORGE_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read %s (FORGE_UPDATE_GOLDEN=1 writes it): %v", golden, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("vuln-list document changed; if intended, FORGE_UPDATE_GOLDEN=1 go test ./internal/vulnscan -run TestBuildDocumentGolden\n%s", got)
	}

	// Filters narrow what is listed, never the verdict.
	in.Filter = Filter{MinSeverity: "high", Fixable: true, IncludeExempt: true}
	filtered := BuildDocument(in)
	if filtered.Gate.Verdict != VerdictBlock || len(filtered.Findings) != 3 || filtered.Counts.Total() != 3 {
		t.Errorf("filtered: verdict %s, %d findings %+v", filtered.Gate.Verdict, len(filtered.Findings), filtered.Counts)
	}
	in.Filter = Filter{Match: "busybox"}
	if shown := BuildDocument(in); len(shown.Findings) != 1 || shown.Findings[0].Package.Name != "busybox" {
		t.Errorf("match by package = %d findings", len(shown.Findings))
	}
	in.Filter = Filter{Match: "CVE-2026-48779", IncludeExempt: true}
	if shown := BuildDocument(in); len(shown.Findings) != 1 || shown.Findings[0].Exemption == nil {
		t.Errorf("match by alias = %+v", shown.Findings)
	}
}

// A ledger that keeps first-seen times itself (a control plane) states them
// per finding, and they win over the scan history; a source that judged its
// findings stale makes the document stale whatever the build time says.
func TestBuildDocumentTakesFirstSeenAndStaleFromTheSource(t *testing.T) {
	t.Parallel()
	f := Finding{ID: "CVE-2026-1", Severity: SeverityLow, Package: Package{Name: "a", Version: "1", PURL: "pkg:golang/a@1"}}
	scan := &Scan{Scanner: ScannerGrype, DBBuiltAt: testNow.Add(-time.Hour), ScannedAt: testNow, Findings: []Finding{f}}
	seen := testNow.Add(-30 * 24 * time.Hour)
	in := DocumentInput{
		Env: "prod", Release: "v1", Gate: release.DefaultDeliveryPolicy().VulnGate, Now: testNow,
		Artifacts: []ArtifactScan{{Artifact: "api", SBOMDigest: "sha256:aa", Latest: scan, FirstSeen: map[string]time.Time{f.Key(): seen}}},
	}
	doc := BuildDocument(in)
	if len(doc.Findings) != 1 || !doc.Findings[0].FirstSeen.Equal(seen) {
		t.Fatalf("first seen = %+v, want %s", doc.Findings, seen)
	}
	if doc.DB.Stale || doc.Gate.Verdict != VerdictPass {
		t.Fatalf("fresh document: db %+v gate %+v", doc.DB, doc.Gate)
	}
	in.Stale = true
	if doc := BuildDocument(in); !doc.DB.Stale || doc.Gate.Verdict != VerdictStale {
		t.Fatalf("source-stale document: db %+v gate %+v", doc.DB, doc.Gate)
	}
}

// A source that judges freshness itself is the only judge of it: a database
// build time older than StaleAfter does not make its scans stale here, and
// its Stale does.
func TestBuildDocumentTakesFreshnessFromASourceThatJudgesIt(t *testing.T) {
	t.Parallel()
	old := &Scan{Scanner: ScannerGrype, DBBuiltAt: testNow.Add(-2 * StaleAfter), ScannedAt: testNow}
	in := DocumentInput{
		Env: "prod", Release: "v1", Gate: release.DefaultDeliveryPolicy().VulnGate, Now: testNow,
		Artifacts: []ArtifactScan{{Artifact: "api", SBOMDigest: "sha256:aa", Latest: old}},
	}
	if doc := BuildDocument(in); !doc.DB.Stale || doc.Gate.Determined {
		t.Fatalf("this machine's rule: db %+v gate %+v, want stale", doc.DB, doc.Gate)
	}
	in.FreshnessFromSource = true
	if doc := BuildDocument(in); doc.DB.Stale || doc.Gate.Verdict != VerdictPass || !doc.Gate.Determined || len(doc.Notes) != 0 {
		t.Fatalf("source-judged fresh: db %+v gate %+v notes %q", doc.DB, doc.Gate, doc.Notes)
	}
	in.Stale = true
	doc := BuildDocument(in)
	if !doc.DB.Stale || doc.Gate.Verdict != VerdictStale || doc.Gate.Determined {
		t.Fatalf("source-judged stale: db %+v gate %+v", doc.DB, doc.Gate)
	}
	if len(doc.Notes) != 1 || !strings.Contains(doc.Notes[0], "judges them stale") {
		t.Errorf("notes = %q, want the source's judgement, not a database age", doc.Notes)
	}
}

// A release-level finding joins the document attributed to no artifact, and
// the gate judges and counts it like any other. One an artifact also carries
// is that artifact's.
func TestBuildDocumentKeepsReleaseFindingsAtReleaseLevel(t *testing.T) {
	t.Parallel()
	crit := Finding{ID: "CVE-2026-1", Severity: SeverityCritical, FixState: FixStateFixed, Package: Package{Name: "a", Version: "1"}}
	low := Finding{ID: "CVE-2026-2", Severity: SeverityLow, Package: Package{Name: "b", Version: "1"}}
	scan := &Scan{Scanner: ScannerGrype, DBBuiltAt: testNow.Add(-time.Hour), ScannedAt: testNow, Findings: []Finding{low}}
	early := testNow.Add(-48 * time.Hour)
	doc := BuildDocument(DocumentInput{
		Env: "prod", Release: "v1", Gate: release.DefaultDeliveryPolicy().VulnGate, Now: testNow,
		Artifacts:       []ArtifactScan{{Artifact: "api", SBOMDigest: "sha256:aa", Latest: scan}, {Artifact: "web", SBOMDigest: "sha256:bb", Latest: &Scan{Scanner: ScannerGrype, DBBuiltAt: testNow.Add(-time.Hour), ScannedAt: testNow}}},
		ReleaseFindings: []ReleaseFinding{{Finding: crit, FirstSeen: early}, {Finding: low, FirstSeen: early}},
	})
	if doc.Gate.Verdict != VerdictBlock || len(doc.Gate.Blocking) != 1 || doc.Counts.Critical != 1 || doc.Counts.Low != 1 || len(doc.Findings) != 2 {
		t.Fatalf("gate %+v counts %+v findings %d", doc.Gate, doc.Counts, len(doc.Findings))
	}
	for _, f := range doc.Findings {
		switch f.ID {
		case crit.ID:
			if f.Artifacts == nil || len(f.Artifacts) != 0 || f.Action != ActionBlock || !f.FirstSeen.Equal(early) {
				t.Errorf("release-level finding = %+v", f)
			}
		case low.ID:
			if strings.Join(f.Artifacts, ",") != "api" || !f.FirstSeen.Equal(early) {
				t.Errorf("artifact finding = %+v, want api's, first seen at the release-level time", f)
			}
		}
	}
	data, err := json.Marshal(doc.Findings[0])
	if err != nil || !strings.Contains(string(data), `"artifacts":[]`) {
		t.Errorf("JSON = %s (%v), want an empty artifacts list", data, err)
	}
}

// The artifacts no SBOM describes are listed beside the coverage, never in
// it: not scanned is for applicable artifacts only.
func TestScanReleaseListsNotApplicableArtifacts(t *testing.T) {
	t.Parallel()
	store, rel := testRelease(t)
	rel.Artifacts["web.sourcemaps"] = release.Artifact{Kind: "oci", SBOM: &release.SBOMRef{Status: release.SBOMStatusNotApplicable, Reason: release.SBOMNotApplicableSourcemaps}}
	// A pin from an older cut, with no ref at all: not applicable by the rule.
	rel.Artifacts["docs"] = release.Artifact{Kind: release.KindGit, Mode: release.ModeSource}
	// A ref claiming not_applicable on an image takes nothing out of the
	// coverage: the rule decides, from the artifact.
	rel.Artifacts["worker"] = release.Artifact{Kind: "oci", SBOM: &release.SBOMRef{Status: release.SBOMStatusNotApplicable, Reason: "says who"}}
	rs, err := ScanRelease(context.Background(), store, nil, Status{}, rel, RescanNever)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range rs.Artifacts {
		names = append(names, a.Artifact)
	}
	if strings.Join(names, ",") != "api,web,worker" {
		t.Errorf("covered artifacts %v, want api,web,worker", names)
	}
	want := []NotApplicableArtifact{
		{Artifact: "docs", Reason: release.SBOMNotApplicableGitSource},
		{Artifact: "web.sourcemaps", Reason: release.SBOMNotApplicableSourcemaps},
	}
	if len(rs.NotApplicable) != len(want) || rs.NotApplicable[0] != want[0] || rs.NotApplicable[1] != want[1] {
		t.Errorf("not applicable %+v, want %+v", rs.NotApplicable, want)
	}
	doc := BuildDocument(DocumentInput{Release: rel.Version, Artifacts: rs.Artifacts, NotApplicable: rs.NotApplicable, Now: testNow})
	if doc.Coverage.Artifacts != 3 || len(doc.Coverage.NotApplicable) != 2 {
		t.Errorf("coverage %+v", doc.Coverage)
	}
	for _, u := range doc.Coverage.Unscanned {
		if u.Artifact == "docs" || u.Artifact == "web.sourcemaps" {
			t.Errorf("%s reads as unscanned", u.Artifact)
		}
	}
	data, err := json.Marshal(doc.Coverage)
	if err != nil || !strings.Contains(string(data), `"not_applicable":[{"artifact":"docs"`) {
		t.Errorf("coverage JSON %s, %v", data, err)
	}
}

// prescanInputStore reuses its read buffer, like a store whose results are
// valid only until the next operation. Workers must receive owned copies.
type prescanInputStore struct {
	FindingsStore
	reads atomic.Int32
	data  []byte
}

func (s *prescanInputStore) GetSBOM(digest string) ([]byte, error) {
	s.reads.Add(1)
	s.data = append(s.data[:0], digest...)
	return s.data, nil
}

func TestPrescanLoadsOwnedInputsBeforeScanning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	built := testNow.Add(-time.Hour)
	db, g, _, _ := newTestDB(t, built, built)
	ledger, rel := testRelease(t)
	store := &prescanInputStore{FindingsStore: ledger}
	first := rel.Artifacts["api"].SBOM.Digest
	other, err := ledger.PutSBOM([]byte(`{"components":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	rel.Artifacts["worker"] = release.Artifact{Kind: "oci", SBOM: &release.SBOMRef{Digest: other, Status: release.SBOMStatusOK}}
	local, err := db.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	inputs := make(chan string, 2)
	db.Run = func(ctx context.Context, c Command) error {
		if got := store.reads.Load(); got != 2 {
			t.Errorf("scanner started after %d SBOM reads, want all 2", got)
		}
		if len(c.Args) > 3 && strings.HasPrefix(c.Args[3], "sbom:") {
			data, err := os.ReadFile(strings.TrimPrefix(c.Args[3], "sbom:"))
			if err != nil {
				return err
			}
			inputs <- string(data)
		}
		return g.run(ctx, c)
	}
	results := prescanDue(ctx, store, &Scanner{DB: db}, local, rel, []string{"api", "worker"}, RescanAlways)
	for name, pre := range results {
		if pre.err != nil || pre.scan == nil {
			t.Fatalf("%s: scan %v, error %v", name, pre.scan, pre.err)
		}
	}
	close(inputs)
	seen := map[string]int{}
	for input := range inputs {
		seen[input]++
	}
	if seen[first] != 1 || seen[other] != 1 {
		t.Errorf("scanned inputs %v, want one owned copy of each SBOM", seen)
	}
}

// A release's due scans run concurrently, bounded, and the pass still stores
// and reads them in artifact order: an artifact sharing an SBOM with an
// earlier one reads that scan back rather than running grype again.
func TestScanReleaseScansConcurrentlyInArtifactOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	built := testNow.Add(-6 * time.Hour)
	db, g, _, _ := newTestDB(t, built, built)
	g.scanDelay = 30 * time.Millisecond
	store, err := ledgerfile.Open(t.TempDir(), "vulnscan-test")
	if err != nil {
		t.Fatal(err)
	}
	rel := &release.Release{Version: "v1.2.0", Artifacts: map[string]release.Artifact{}}
	for i := 0; i < 8; i++ {
		digest, err := store.PutSBOM([]byte(fmt.Sprintf(`{"bomFormat":"CycloneDX","specVersion":"1.6","serialNumber":"urn:uuid:%d","components":[]}`, i)))
		if err != nil {
			t.Fatal(err)
		}
		rel.Artifacts[fmt.Sprintf("img-%d", i)] = release.Artifact{Kind: "oci", SBOM: &release.SBOMRef{Digest: digest, Status: release.SBOMStatusOK, Source: release.SBOMSourceImage}}
	}
	// "img-9" names img-0's SBOM: the same bytes shipped twice.
	rel.Artifacts["img-9"] = rel.Artifacts["img-0"]
	local, err := db.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := ScanRelease(ctx, store, &Scanner{DB: db}, local, rel, RescanIfNewer)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rescanned != 8 || g.scans.Load() != 8 {
		t.Errorf("rescanned %d (grype scans %d), want one per distinct SBOM (8)", rs.Rescanned, g.scans.Load())
	}
	if p := g.scanPeak.Load(); p < 2 || p > 4 {
		t.Errorf("%d scans in flight at once, want 2..4 (scanParallelism)", p)
	}
	if len(rs.Artifacts) != 9 {
		t.Fatalf("artifacts = %d, want 9", len(rs.Artifacts))
	}
	for _, a := range rs.Artifacts {
		if a.Latest == nil || len(a.History) != 1 || a.Reason != "" {
			t.Errorf("%s: latest %v, %d scan(s), reason %q; want its one stored scan", a.Artifact, a.Latest != nil, len(a.History), a.Reason)
		}
	}
	// Read again: every scan is in the ledger, nothing is due.
	again, err := ScanRelease(ctx, store, &Scanner{DB: db}, local, rel, RescanIfNewer)
	if err != nil || again.Rescanned != 0 || g.scans.Load() != 8 {
		t.Errorf("second read rescanned %d (grype scans %d, err %v), want none", again.Rescanned, g.scans.Load(), err)
	}
}
