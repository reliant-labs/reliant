package vulnscan

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"

	"github.com/reliant-labs/forge/internal/ledgerfile"
	"github.com/reliant-labs/forge/pkg/release"
)

// FindingsStore is the machine ledger as a scan of a release needs it: the
// SBOM bytes a release names, and the scans of them. *ledgerfile.Store
// satisfies it.
type FindingsStore interface {
	GetSBOM(digest string) ([]byte, error)
	PutFindings(r ledgerfile.FindingsRecord) error
	ListFindings(sbomDigest string) ([]ledgerfile.FindingsRecord, error)
}

// ShipsCode reports whether an artifact is code that ships, which an SBOM
// describes and the gate covers: an image, a host binary, an npm package or
// a Go module. A git source pin (a frontend built from another repository)
// names a commit, not bytes, and a frontend's source maps are debugging data,
// so neither gets an SBOM at the cut (each records one marked not applicable),
// and neither leaves a release "not scanned". It is release.SBOMApplicable,
// the one rule the cut's SBOM step (internal/cli/build_sbom.go) applies too.
func ShipsCode(name string, art release.Artifact) bool {
	return release.SBOMApplicable(name, art)
}

// Record wraps a scan of one SBOM in the ledger's envelope; the scan itself
// is the body.
func Record(sbomDigest string, s *Scan) (ledgerfile.FindingsRecord, error) {
	body, err := json.Marshal(s)
	if err != nil {
		return ledgerfile.FindingsRecord{}, err
	}
	return ledgerfile.FindingsRecord{
		SBOMDigest:     sbomDigest,
		Scanner:        s.Scanner,
		ScannerVersion: s.ScannerVersion,
		DBSchema:       s.DBSchema,
		DBBuiltAt:      s.DBBuiltAt,
		ScannedAt:      s.ScannedAt,
		Body:           body,
	}, nil
}

// ScanOf reads a stored record's body back into a Scan. A body some other
// writer stored under another schema is an error, never an empty scan.
func ScanOf(r ledgerfile.FindingsRecord) (*Scan, error) {
	var s Scan
	if err := json.Unmarshal(r.Body, &s); err != nil {
		return nil, fmt.Errorf("findings for %s (db %s): %w", r.SBOMDigest, r.DBBuiltAt.Format("2006-01-02T15:04Z"), err)
	}
	if s.Schema != ScanSchema {
		return nil, fmt.Errorf("findings for %s (db %s) are %q, not %s", r.SBOMDigest, r.DBBuiltAt.Format("2006-01-02T15:04Z"), s.Schema, ScanSchema)
	}
	if s.Findings == nil {
		s.Findings = []Finding{}
	}
	return &s, nil
}

// Rescan says when ScanRelease runs the scanner instead of reading the
// ledger.
type Rescan int

const (
	// RescanNever only reads what the ledger holds.
	RescanNever Rescan = iota
	// RescanIfNewer rescans an SBOM never scanned, or last scanned with an
	// older database than the one on this machine (`forge vuln list`: the
	// machine ledger's rescan on read).
	RescanIfNewer
	// RescanAlways scans every SBOM again (`forge vuln scan --release`).
	RescanAlways
)

// ReleaseScan is what ScanRelease learned about a release.
type ReleaseScan struct {
	// Artifacts are the release's artifacts, sorted by name.
	Artifacts []ArtifactScan
	// NotApplicable are the release's artifacts no SBOM describes
	// (NotApplicableOf): outside Artifacts, and outside the coverage.
	NotApplicable []NotApplicableArtifact
	// Notes are what the reader should know but that changed no verdict:
	// a rescan that failed while an older scan stood in for it, and an
	// SBOM recorded as not listing everything its subject holds
	// (release.SBOMRef.Coverage).
	Notes []string
	// Rescanned counts the SBOMs scanned (and stored) by this call.
	Rescanned int
}

// ScanRelease gathers the latest scan of every artifact of rel, rescanning
// per policy and storing each new scan in the ledger.
//
// local is the database on this machine (DB.Status); scanner may be nil when
// there is nothing to scan with, which makes every policy RescanNever. A
// rescan is attempted only against a local database that is present and not
// stale: a stale one could only produce a stale verdict, and grype refuses it
// anyway.
func ScanRelease(ctx context.Context, store FindingsStore, scanner *Scanner, local Status, rel *release.Release, policy Rescan) (ReleaseScan, error) {
	out := ReleaseScan{NotApplicable: NotApplicableOf(rel), Notes: CoverageNotes(rel)}
	names := make([]string, 0, len(rel.Artifacts))
	for name, art := range rel.Artifacts {
		// An artifact that ships no code (a source pin, source maps) has
		// no SBOM by design (ShipsCode): it is not part of the coverage.
		if ShipsCode(name, art) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	canScan := scanner != nil && local.Present && !local.Stale(scanner.DB.now())
	var prescanned map[string]*prescan
	if canScan && policy != RescanNever {
		prescanned = prescanDue(ctx, store, scanner, local, rel, names, policy)
	}
	for _, name := range names {
		art := rel.Artifacts[name]
		a := ArtifactScan{Artifact: name}
		if !art.SBOM.HasSBOM() {
			a.Reason = "no SBOM"
			if art.SBOM != nil && art.SBOM.Reason != "" {
				a.Reason = "no SBOM: " + art.SBOM.Reason
			}
			out.Artifacts = append(out.Artifacts, a)
			continue
		}
		a.SBOMDigest = art.SBOM.Digest
		pre := prescanned[name]
		var err error
		if pre != nil && pre.loaded {
			a.History, err = pre.history, pre.historyErr
		} else {
			a.History, err = scanHistory(store, a.SBOMDigest)
		}
		if err != nil {
			return out, err
		}
		if n := len(a.History); n > 0 {
			a.Latest = a.History[n-1]
		}
		if scanDue(policy, local, a.History) && canScan {
			s, err := scanAndStore(ctx, store, scanner, a.SBOMDigest, pre)
			if err != nil {
				if a.Latest == nil {
					a.Reason = "scan failed: " + err.Error()
				} else {
					out.Notes = append(out.Notes, fmt.Sprintf("%s: rescan failed (%v); showing the scan with the database built %s", name, err, a.Latest.DBBuiltAt.Format("2006-01-02")))
				}
			} else {
				a.History = append(a.History, s)
				a.Latest = s
				out.Rescanned++
			}
		}
		if a.Latest == nil && a.Reason == "" {
			a.Reason = "never scanned"
		}
		out.Artifacts = append(out.Artifacts, a)
	}
	return out, nil
}

// CoverageNotes are rel's SBOM coverage notes (release.SBOMRef.Coverage),
// each naming the SBOM it is about: every artifact's, by name, then the
// release's source SBOM. A scan of an SBOM that does not list every package
// its subject holds is a clean scan of what it lists, not of the subject.
func CoverageNotes(rel *release.Release) []string {
	if rel == nil {
		return nil
	}
	var out []string
	names := make([]string, 0, len(rel.Artifacts))
	for name := range rel.Artifacts {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if ref := rel.Artifacts[name].SBOM; ref != nil && ref.Coverage != "" {
			out = append(out, fmt.Sprintf("%s: its SBOM is incomplete, so its scan is too: %s", name, ref.Coverage))
		}
	}
	if ref := rel.SourceSBOM; ref != nil && ref.Coverage != "" {
		out = append(out, "the release's source SBOM is incomplete: "+ref.Coverage)
	}
	return out
}

// scanParallelism bounds the grype scans ScanRelease runs at once. Each is a
// grype child reading the shared database (Scanner.Scan takes its lock
// shared), seconds of CPU apiece; a release of a dozen images scanned one
// after another was most of a minute of every cut.
const scanParallelism = 4

// scanHistory validates every body, not just the latest record's envelope.
func scanHistory(store FindingsStore, digest string) ([]*Scan, error) {
	records, err := store.ListFindings(digest)
	if err != nil {
		return nil, err
	}
	var history []*Scan
	for _, r := range records {
		s, err := ScanOf(r)
		if err != nil {
			return nil, err
		}
		history = append(history, s)
	}
	return history, nil
}

func scanDue(policy Rescan, local Status, history []*Scan) bool {
	switch policy {
	case RescanAlways:
		return true
	case RescanIfNewer:
		return len(history) == 0 || local.BuiltAt.After(history[len(history)-1].DBBuiltAt)
	default:
		return false
	}
}

// prescan holds an artifact's scan and, for the first use of an SBOM, the
// validated history (or error) that the ordered pass must consume.
type prescan struct {
	scan       *Scan
	err        error
	loaded     bool
	history    []*Scan
	historyErr error
}

// prescanDue runs due scans concurrently, keyed by artifact so RescanAlways
// overlaps even repeated SBOMs. Only the first use keeps the loaded history:
// later artifacts must read back the earlier artifact's ordered writes.
// RescanIfNewer schedules only that first use; a failed scan or store can
// still make a later use due, in which case the pass retries inline.
func prescanDue(ctx context.Context, store FindingsStore, scanner *Scanner, local Status, rel *release.Release, names []string, policy Rescan) map[string]*prescan {
	seen := map[string]bool{}
	out := map[string]*prescan{}
	var due []string
	for _, name := range names {
		art := rel.Artifacts[name]
		if !art.SBOM.HasSBOM() {
			continue
		}
		digest := art.SBOM.Digest
		if seen[digest] {
			if policy == RescanAlways {
				out[name] = &prescan{}
				due = append(due, name)
			}
			continue
		}
		seen[digest] = true
		history, err := scanHistory(store, digest)
		out[name] = &prescan{loaded: true, history: history, historyErr: err}
		if err != nil {
			break // preserve this error for the pass; nothing after it is reached
		}
		if scanDue(policy, local, history) {
			due = append(due, name)
		}
	}
	// FindingsStore need not support concurrent calls. Load every input before
	// starting workers, copying it so even a store's reused buffer is safe.
	inputs := make(map[string][]byte, len(due))
	for _, name := range due {
		data, err := store.GetSBOM(rel.Artifacts[name].SBOM.Digest)
		out[name].err = err
		if err == nil {
			inputs[name] = append([]byte(nil), data...)
		}
	}
	sem := make(chan struct{}, scanParallelism)
	var wg sync.WaitGroup
	for _, name := range due {
		if out[name].err != nil {
			continue
		}
		wg.Add(1)
		go func(p *prescan, data []byte) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			p.scan, p.err = scanner.ScanSBOM(ctx, data)
		}(out[name], inputs[name])
	}
	wg.Wait()
	return out
}

// scanSBOMOf reads digest's SBOM from the ledger and scans it.
func scanSBOMOf(ctx context.Context, store FindingsStore, scanner *Scanner, digest string) (*Scan, error) {
	data, err := store.GetSBOM(digest)
	if err != nil {
		return nil, err
	}
	return scanner.ScanSBOM(ctx, data)
}

// scanAndStore scans digest's SBOM — or takes the scan prescanDue already
// ran for it — and stores it in the ledger.
func scanAndStore(ctx context.Context, store FindingsStore, scanner *Scanner, digest string, pre *prescan) (*Scan, error) {
	var s *Scan
	var err error
	if pre != nil {
		s, err = pre.scan, pre.err
	} else {
		s, err = scanSBOMOf(ctx, store, scanner, digest)
	}
	if err != nil {
		return nil, err
	}
	rec, err := Record(digest, s)
	if err != nil {
		return nil, err
	}
	if err := store.PutFindings(rec); err != nil {
		return nil, fmt.Errorf("store the scan of %s: %w", digest, err)
	}
	return s, nil
}
