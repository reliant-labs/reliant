package cli

// The observability files of a release bundle (console v2 contract K4).
//
// A bundle carries, beside its manifests, every dashboard the project's
// release should show and the metrics schema of the binary it ships:
//
//	observability/dashboards/<name>.json   see obsdash.CollectBundleSet
//	observability/metrics-schema.json      bin/observability/metrics-schema.json
//	runbooks/index.json, runbooks/<name>[_gen].md
//	                                       every repo runbook page (docs/runbooks/,
//	                                       docs/runbook.md): runbookgen.BundleFiles,
//	                                       contract in pkg/release/runbooks.go
//
// Nothing applies them; the control plane reads them when the release is
// promoted. They are validated when the release is CUT, with file:line errors,
// because a dashboard that fails in the console is found by a customer, and a
// runbook page that fails there is found by whoever is on call.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/internal/obsdash"
	"github.com/reliant-labs/forge/internal/runbookgen"
	"github.com/reliant-labs/forge/pkg/dashspec"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/servicecatalog"
)

// collectObservabilityFiles assembles the bundle's observability set from the
// project and the build output directory ("" means bin).
func collectObservabilityFiles(projectDir, outputDir string) (obsdash.BundleSet, error) {
	return collectRenderedObservabilityFiles(projectDir, outputDir, nil)
}

func collectRenderedObservabilityFiles(projectDir, outputDir string, resolved *obsdash.Spec) (obsdash.BundleSet, error) {
	if outputDir == "" {
		outputDir = "bin"
	}
	if !filepath.IsAbs(outputDir) {
		outputDir = filepath.Join(projectDir, outputDir)
	}
	in := obsdash.BundleSetInput{ProjectDir: projectDir, Resolved: resolved}
	raw, err := os.ReadFile(filepath.Join(outputDir, filepath.FromSlash(MetricsSchemaArtifact)))
	switch {
	case err == nil:
		in.MetricsSchema = raw
	case os.IsNotExist(err):
	default:
		return obsdash.BundleSet{}, err
	}
	return obsdash.CollectBundleSet(in)
}

// dashboardDeclarationFor validates preview dashboards from precisely the
// selected declaration. It neither re-renders nor writes global dashboard state.
func dashboardDeclarationFor(ctx context.Context, projectDir, env string, probed *KCLEntities) (*KCLEntities, error) {
	entities, err := declarationFor(ctx, projectDir, env, probed)
	if err != nil {
		return nil, err
	}
	if _, err := renderedObservabilitySet(projectDir, "", entities); err != nil {
		return nil, err
	}
	return entities, nil
}

func renderedObservabilitySet(projectDir, outputDir string, entities *KCLEntities) (obsdash.BundleSet, error) {
	resolved, err := dashboardSpecForEntities(projectDir, entities)
	if err != nil {
		return obsdash.BundleSet{}, err
	}
	return collectRenderedObservabilityFiles(projectDir, outputDir, resolved)
}

// withholdServiceCatalog drops the service catalog from files unless reader
// is a control plane that POSITIVELY names [release.BundleFeatureServiceCatalog],
// and reports whether it did. Default deny: a nil reader — a bundle built
// against the machine ledger, which is how a claimable deploy builds before it
// records the bytes on a control plane it never asked — withholds it too. A
// bundle may reach a control plane by a path that never consulted its
// capabilities, and one whose layer validator predates the catalog refuses
// the whole bundle. Only a control plane reads the catalog, so withholding it
// from a local bundle costs nothing.
func withholdServiceCatalog(files []bundle.ObservabilityFile, reader *release.BundleReader) ([]bundle.ObservabilityFile, bool) {
	if reader != nil && reader.Supports(release.BundleFeatureServiceCatalog) {
		return files, false
	}
	return dropServiceCatalog(files)
}

// withholdUnservedDashboards drops, unless reader is a control plane that
// POSITIVELY names [release.CapabilityServesDashboardFilterParams], every
// dashboard such a control plane is needed for: the Overview page's card
// dashboards (obsdash.CardDashboards) and any dashboard whose sql panels read
// filter params ({f_<name>:String}), which an older control plane cannot run.
// It returns the dropped dashboards' ids. Default deny, as for the service
// catalog: a nil reader (the machine ledger, or a claimable deploy before it
// records) withholds them too, so a bundle never reaches a control plane that
// cannot serve what it carries, by any path.
func withholdUnservedDashboards(files []bundle.ObservabilityFile, reader *release.BundleReader) ([]bundle.ObservabilityFile, []string) {
	if reader != nil && reader.Supports(release.CapabilityServesDashboardFilterParams) {
		return files, nil
	}
	out := make([]bundle.ObservabilityFile, 0, len(files))
	var dropped []string
	for _, f := range files {
		if id, unserved := needsFilterParamServer(f); unserved {
			dropped = append(dropped, id)
			continue
		}
		out = append(out, f)
	}
	return out, dropped
}

// needsFilterParamServer reports whether f is a dashboard only a control plane
// that names release.CapabilityServesDashboardFilterParams serves, and its id.
func needsFilterParamServer(f bundle.ObservabilityFile) (string, bool) {
	if !strings.HasPrefix(f.Path, release.BundleDashboardsPath+"/") || !strings.HasSuffix(f.Path, ".json") {
		return "", false
	}
	var d obsdash.Dashboard
	if json.Unmarshal(f.Data, &d) != nil {
		return "", false
	}
	if obsdash.IsCardDashboard(d.ID) || len(d.FilterParams) > 0 {
		return d.ID, true
	}
	reads := func(sql string) bool {
		for _, u := range dashspec.UsedSQLParams(sql) {
			if filterParamID.MatchString(u.Name) {
				return true
			}
		}
		return false
	}
	panels := append([]obsdash.Panel(nil), d.Panels...)
	for _, p := range d.Panels {
		if p.Attention != nil {
			panels = append(panels, p.Attention.Figures...)
		}
	}
	for _, p := range panels {
		if reads(p.SQL) || reads(p.TrendSQL) || reads(p.SubtitleSQL) {
			return d.ID, true
		}
	}
	return "", false
}

var filterParamID = regexp.MustCompile(dashspec.FilterParamIDPattern)

// dropServiceCatalog returns files without the service catalog, and whether
// it was there.
func dropServiceCatalog(files []bundle.ObservabilityFile) ([]bundle.ObservabilityFile, bool) {
	out := make([]bundle.ObservabilityFile, 0, len(files))
	for _, f := range files {
		if f.Path != servicecatalog.BundlePath {
			out = append(out, f)
		}
	}
	return out, len(out) != len(files)
}

// withholdRunbooks drops the runbook pages (release.BundleRunbooksPath) from
// files unless reader is a control plane that POSITIVELY names
// [release.BundleFeatureRunbooks], and reports whether it dropped any. Default
// deny, as for the service catalog: a control plane whose layer validator
// predates runbooks/ refuses the whole bundle, and a nil reader (the machine
// ledger, or a claimable deploy before it records) may still reach one.
func withholdRunbooks(files []bundle.ObservabilityFile, reader *release.BundleReader) ([]bundle.ObservabilityFile, bool) {
	if reader != nil && reader.Supports(release.BundleFeatureRunbooks) {
		return files, false
	}
	out := make([]bundle.ObservabilityFile, 0, len(files))
	for _, f := range files {
		if !strings.HasPrefix(f.Path, release.BundleRunbooksPath+"/") {
			out = append(out, f)
		}
	}
	return out, len(out) != len(files)
}

// runbooksWithheldNoted holds the envs whose withheld-runbooks note this
// process has printed (see catalogWithheldNoted).
var runbooksWithheldNoted sync.Map

// noteRunbooksWithheld prints, once per env, that the runbook pages stayed
// behind.
func noteRunbooksWithheld(w io.Writer, env string) {
	if _, seen := runbooksWithheldNoted.LoadOrStore(env, true); seen {
		return
	}
	fmt.Fprintf(w, "[bundle] Note: the runbook pages were not uploaded: this control plane does not accept them yet (%s), "+
		"so its console will not show env %s's repo runbooks for this release. The deploy is unaffected.\n", release.BundleFeatureRunbooks, env)
}

// catalogWithheldNoted holds the envs whose withheld-catalog note this
// process has printed: a deploy renders the bundle more than once (plan,
// then write), and the fact is worth saying once.
var catalogWithheldNoted sync.Map

// noteServiceCatalogWithheld prints, once per env, that the catalog stayed
// behind.
func noteServiceCatalogWithheld(w io.Writer, env string) {
	if _, seen := catalogWithheldNoted.LoadOrStore(env, true); seen {
		return
	}
	fmt.Fprintf(w, "[bundle] Note: the service catalog was not uploaded: this control plane does not accept it yet, "+
		"so the RPC explorer will lack env %s's declared routes. The deploy is unaffected.\n", env)
}

// bundleObservabilityFiles is the set as bundle files. A set that does not
// validate fails a strict write (the build and cut) and is dropped with a
// warning otherwise.
func bundleObservabilityFiles(projectDir string, in bundleBuildInputs, entities *KCLEntities) ([]bundle.ObservabilityFile, error) {
	runbooks, err := runbookgen.BundleFiles(projectDir)
	if err != nil {
		if in.StrictObservability {
			return nil, err
		}
		fmt.Fprintf(in.errWriter(), "[bundle] Warning: the bundle carries no runbook pages, because they do not validate:\n%v\n", err)
		runbooks = nil
	}
	set, err := renderedObservabilitySet(projectDir, in.OutputDir, entities)
	if err != nil {
		if in.StrictObservability {
			return nil, err
		}
		fmt.Fprintf(in.errWriter(), "[bundle] Warning: the bundle carries no dashboards, because they do not validate:\n%v\n", err)
		set = obsdash.BundleSet{}
	}
	for _, n := range set.Notes {
		fmt.Fprintf(in.errWriter(), "[bundle] Note: %s\n", n)
	}
	files := obsdash.BundleFiles(set)
	out := make([]bundle.ObservabilityFile, 0, len(files)+len(runbooks))
	for _, f := range files {
		out = append(out, bundle.ObservabilityFile{Path: f.Path, Data: f.Data})
	}
	for _, f := range runbooks {
		out = append(out, bundle.ObservabilityFile{Path: f.Path, Data: f.Data})
	}
	raw, readErr := os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(servicecatalog.GeneratedPath)))
	if readErr == nil {
		catalog, err := servicecatalog.Decode(raw)
		if err != nil {
			return nil, err
		}
		// The bundle copy is what a control plane serves to a browser: only
		// what its readers use, so it does not grow past their bounds with
		// the project (reliant's: 2.1 MB compact in full, ~0.4 MB reduced).
		servicecatalog.ForBundle(&catalog)
		// gen/ names each declaration by symbol, so unrelated edits never
		// make it stale; the bundle carries the line, resolved here against
		// the very source being built.
		servicecatalog.Locate(&catalog, func(rel string) ([]byte, error) {
			return os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(rel)))
		})
		// gen/ keeps the indented form for reviewable diffs; the bundle, which
		// the control plane serves to a browser, carries the compact one (a
		// third smaller for a large project).
		located, err := json.Marshal(catalog)
		if err != nil {
			return nil, err
		}
		out = append(out, bundle.ObservabilityFile{Path: servicecatalog.BundlePath, Data: located})
	} else if !os.IsNotExist(readErr) {
		return nil, readErr
	}
	return out, nil
}
