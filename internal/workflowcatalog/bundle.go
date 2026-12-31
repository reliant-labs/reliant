// Copyright (c) 2025 Reliant Labs

package workflowcatalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"testing/fstest"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/preset"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/serveraction"
	"github.com/reliant-labs/reliant/internal/workflow/definitionindex"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// Bundle is what one publish uploads: the root workflow, the child workflows
// it references, and the presets it applies. Paths are slash-separated and
// relative to the directory they would sit in in a project: Workflows to
// .reliant/workflows, Presets to .reliant/presets. A bundle is read by the
// same rule a project's checkout is (definitionindex), so a directory that
// works in a project publishes as it is.
type Bundle struct {
	Workflows []File
	Presets   []File
}

// File is one file of a bundle.
type File struct {
	Path    string
	Content []byte
}

// Limits bound what an org may publish. They are an untrusted-definition
// defence (dev-docs/design/reliant-engine.md §8.2) as much as a quota: a
// published bundle is parsed, validated and indexed by the server, and read by
// every run of it.
type Limits struct {
	// MaxWorkflowFiles and MaxPresetFiles bound a bundle's files.
	MaxWorkflowFiles, MaxPresetFiles int
	// MaxFileBytes bounds one file, MaxBundleBytes the whole bundle.
	MaxFileBytes, MaxBundleBytes int
	// MaxNodes bounds one workflow definition's nodes, inline sub-workflows
	// counted.
	MaxNodes int
	// MaxDepth bounds how deep the root's static sub-workflow tree goes: the
	// root is depth 1, a workflow it runs as a node depth 2.
	MaxDepth int
	// MaxWorkflowsPerOrg bounds how many names an org may publish, and
	// MaxVersionsPerWorkflow how many versions one name may have.
	MaxWorkflowsPerOrg, MaxVersionsPerWorkflow int
	// MaxLabelsPerWorkflow bounds one name's promote labels.
	MaxLabelsPerWorkflow int
}

// DefaultLimits are the limits every org publishes under.
func DefaultLimits() Limits { return defaultLimits }

var defaultLimits = Limits{
	MaxWorkflowFiles:       64,
	MaxPresetFiles:         64,
	MaxFileBytes:           256 << 10,
	MaxBundleBytes:         2 << 20,
	MaxNodes:               200,
	MaxDepth:               8,
	MaxWorkflowsPerOrg:     500,
	MaxVersionsPerWorkflow: 1000,
	MaxLabelsPerWorkflow:   20,
}

// Prepared is a bundle that passed the publish gate: indexed, parsed,
// validated, and in the form a run reads it.
type Prepared struct {
	// Name is the catalog name: the slug of the root workflow's name:.
	Name string
	// Root is the root workflow, parsed.
	Root *reliantv1.Workflow
	// Workflows and Presets are the bundle as stored (and as a run's
	// resolver reads it: config.ProjectWorkflowIndex, PinnedPresets).
	Workflows []projectconfig.StoredWorkflow
	Presets   []projectconfig.StoredPreset
	// WorkflowsJSON and PresetsJSON are those, encoded; PresetsJSON is nil
	// for no presets.
	WorkflowsJSON string
	PresetsJSON   *string
	// Hash is BundleHash of the bundle.
	Hash string
	// Size is the bundle's content in bytes.
	Size int
	// MachineRequirements is what a run of the root needs a machine for
	// (a shell `run`, a worktree, ...); empty when it can run with none.
	MachineRequirements []string
}

// Problems is a bundle the publish gate refused, with every reason found.
// It crosses the API as InvalidArgument (svcerr) with ReasonInvalidWorkflow.
type Problems struct{ List []string }

func (p *Problems) Error() string {
	return "the workflow cannot be published: " + strings.Join(p.List, "; ")
}

func (p *Problems) add(format string, args ...any) {
	p.List = append(p.List, fmt.Sprintf(format, args...))
}

func (p *Problems) err() error {
	if len(p.List) == 0 {
		return nil
	}
	return p
}

// Prepare runs the publish gate over a bundle: the limits, the same strict
// parse and static tree validation automation enable uses
// (launch.ResolveValidatedRunWorkflowOn), and the untrusted-definition rules
// (§8.2). name names the root workflow; "" is allowed when the bundle holds
// exactly one workflow. A refusal is a *Problems; any other error is the
// gate failing to run.
func Prepare(ctx context.Context, name string, b Bundle, lim Limits) (*Prepared, error) {
	problems := &Problems{}
	checkFiles(problems, "workflow", b.Workflows, lim.MaxWorkflowFiles, lim.MaxFileBytes)
	checkFiles(problems, "preset", b.Presets, lim.MaxPresetFiles, lim.MaxFileBytes)
	size := 0
	for _, f := range append(append([]File(nil), b.Workflows...), b.Presets...) {
		size += len(f.Content)
	}
	if size > lim.MaxBundleBytes {
		problems.add("the bundle is %d bytes; at most %d may be published", size, lim.MaxBundleBytes)
	}
	if len(b.Workflows) == 0 {
		problems.add("the bundle holds no workflow")
	}
	if err := problems.err(); err != nil {
		return nil, err
	}

	// Index it by the rule a project's checkout is indexed by.
	catalog, err := definitionindex.Read(ctx, []definitionindex.Source{{
		Workflows: mapFS(b.Workflows), Presets: mapFS(b.Presets),
	}})
	if err != nil {
		return nil, &Problems{List: []string{err.Error()}}
	}
	indexed := map[string]bool{}
	for _, w := range catalog.Workflows {
		indexed[w.RelativePath] = true
	}
	for _, f := range b.Workflows {
		if rel := workflowref.RelativePath("", f.Path); !indexed[rel] {
			problems.add("%s is not a workflow definition: a workflow file sits directly in the workflows directory, and scenarios are not published", f.Path)
		}
	}
	stored := catalog.StoredWorkflows()
	presets := catalog.StoredPresets()

	// Every file parses, strictly: unknown keys are errors.
	parsedByPath := map[string]*reliantv1.Workflow{}
	for _, w := range stored {
		wf, err := wfyaml.ParseWorkflow([]byte(w.YAMLContent))
		if err != nil {
			problems.add("%s does not parse: %v", w.RelativePath, err)
			continue
		}
		parsedByPath[w.RelativePath] = wf
	}
	for _, p := range presets {
		if _, err := preset.ParsePreset([]byte(p.YAMLContent), p.Name); err != nil {
			problems.add("preset %s does not parse: %v", p.RelativePath, err)
		}
	}
	if err := problems.err(); err != nil {
		return nil, err
	}

	// The root, and the names it is addressed by.
	index := projectconfig.ProjectWorkflowIndex(stored)
	for _, e := range index.Entries() {
		if e.Problem != nil {
			problems.add("%v", e.Problem)
		}
	}
	for _, w := range index.Warnings() {
		problems.add("%v", w)
	}
	root, err := rootEntry(index, name)
	if err != nil {
		problems.add("%v", err)
		return nil, problems
	}
	catalogName := root.named()
	if err := ValidateName(catalogName); err != nil {
		problems.add("%v", err)
	}
	rootWf := parsedByPath[root.rel]
	if err := problems.err(); err != nil {
		return nil, err
	}

	workflowsJSON, err := json.Marshal(stored)
	if err != nil {
		return nil, err
	}
	var presetsJSON *string
	if len(presets) > 0 {
		encoded, err := json.Marshal(presets)
		if err != nil {
			return nil, err
		}
		s := string(encoded)
		presetsJSON = &s
	}
	p := &Prepared{
		Name: catalogName, Root: rootWf, Workflows: stored, Presets: presets,
		WorkflowsJSON: string(workflowsJSON), PresetsJSON: presetsJSON,
		Hash: BundleHash(stored, presets), Size: size,
	}

	// Untrusted-definition rules (§8.2), over every definition published.
	for _, w := range stored {
		checkDefinition(problems, w.RelativePath, parsedByPath[w.RelativePath], lim.MaxNodes)
	}
	resolver := newCandidateResolver(p)
	load := func(ref string) (*reliantv1.Workflow, error) {
		return launch.ResolveRunWorkflowOn(ctx, resolver, candidateScope(p), ref)
	}
	checkDepth(problems, catalogName, rootWf, load, lim.MaxDepth)
	if err := problems.err(); err != nil {
		return nil, err
	}

	// The static gate automation enable uses: strict resolution of the root
	// and every child it names, against the bundle alone, and validation of
	// the whole tree with its presets.
	if _, err := launch.ResolveValidatedRunWorkflowOn(ctx, resolver, candidateScope(p), catalogName); err != nil {
		var lookup *launch.WorkflowLookupError
		if errors.As(err, &lookup) {
			return nil, err // the gate could not run: not a verdict
		}
		return nil, &Problems{List: []string{err.Error()}}
	}

	p.MachineRequirements = v2.MachineRequirements(rootWf, nil, v2.WorkflowRefLoader(load), tools.PreflightConfig()).Hard
	return p, nil
}

// checkFiles checks a bundle directory's files: their count, their size,
// and that each path is a clean relative YAML path, named once.
func checkFiles(problems *Problems, kind string, files []File, maxFiles, maxBytes int) {
	if len(files) > maxFiles {
		problems.add("the bundle holds %d %s files; at most %d may be published", len(files), kind, maxFiles)
	}
	seen := map[string]bool{}
	for _, f := range files {
		switch {
		case f.Path == "" || !fs.ValidPath(f.Path) || f.Path == ".":
			problems.add("%s file path %q must be a relative slash-separated path with no . or .. elements", kind, f.Path)
		case !workflowref.IsYAML(f.Path):
			problems.add("%s file %s must be a .yaml or .yml file", kind, f.Path)
		case seen[f.Path]:
			problems.add("%s file %s appears twice", kind, f.Path)
		}
		seen[f.Path] = true
		if len(f.Content) > maxBytes {
			problems.add("%s file %s is %d bytes; at most %d", kind, f.Path, len(f.Content), maxBytes)
		}
	}
}

// mapFS serves a bundle directory to definitionindex. A file whose path is
// invalid was already refused by checkFiles.
func mapFS(files []File) fs.FS {
	if len(files) == 0 {
		return nil
	}
	m := fstest.MapFS{}
	for _, f := range files {
		m[f.Path] = &fstest.MapFile{Data: f.Content, Mode: 0o644}
	}
	return m
}

// rootInfo is the bundle's root workflow.
type rootInfo struct {
	entry *workflowref.Entry
	rel   string
}

// named is the root's catalog name: the slug its name: is addressed by.
func (r rootInfo) named() string {
	return r.entry.Slug
}

func rootEntry(index *workflowref.Index, name string) (rootInfo, error) {
	entries := index.Entries()
	if strings.TrimSpace(name) == "" {
		if len(entries) != 1 {
			return rootInfo{}, fmt.Errorf("the bundle holds %d workflows; name the one to publish", len(entries))
		}
		e := entries[0]
		if e.Slug == "" {
			return rootInfo{}, fmt.Errorf("%s declares no name: field", e.Path)
		}
		return rootInfo{entry: e, rel: workflowref.RelativePath(e.Repo, e.Path)}, nil
	}
	slug := workflowref.Slug(name)
	if slug == "" {
		return rootInfo{}, fmt.Errorf("%q is not a workflow name", name)
	}
	e, err := index.Lookup(slug)
	if err != nil {
		return rootInfo{}, err
	}
	return rootInfo{entry: e, rel: workflowref.RelativePath(e.Repo, e.Path)}, nil
}

// checkDefinition applies the per-definition untrusted-definition rules: the
// node budget, no hosted use grant (a Reliant-internal integration, such as
// hosted_use: reliant_approvals), and no server action (`uses: reliant/...`,
// Reliant's own pipeline actions). Integration actions run on the org's own
// connections and are allowed.
func checkDefinition(problems *Problems, where string, wf *reliantv1.Workflow, maxNodes int) {
	nodes := 0
	var walk func(wf *reliantv1.Workflow, at string)
	walk = func(wf *reliantv1.Workflow, at string) {
		for _, n := range wf.GetNodes() {
			nodes++
			nodeAt := at + n.GetId()
			if a := n.GetAction(); n.GetType() == model.NodeTypeAction && a != nil {
				if a.GetHostedUse() != nil {
					problems.add("%s: node %s uses hosted_use, which a published workflow may not", where, nodeAt)
				}
				if uses := model.CelStringRaw(a.GetUses()); serveraction.IsRef(uses) {
					problems.add("%s: node %s uses %s, a Reliant-internal action a published workflow may not use", where, nodeAt, strings.TrimSpace(uses))
				}
			}
			if inline := inlineOf(n); inline != nil {
				walk(inline, nodeAt+".inline.")
			}
		}
		if wf.GetOnFailure() != nil {
			walk(wf.GetOnFailure(), at+"on_failure.")
		}
		if wf.GetFinally() != nil {
			walk(wf.GetFinally(), at+"finally.")
		}
	}
	walk(wf, "")
	if nodes > maxNodes {
		problems.add("%s has %d nodes; a published workflow may have at most %d", where, nodes, maxNodes)
	}
}

// checkDepth refuses a root whose static sub-workflow tree is deeper than
// maxDepth, or that runs itself (a cycle through literal refs). A ref that is
// a template resolves only at run time, against the same bundle.
func checkDepth(problems *Problems, rootName string, root *reliantv1.Workflow, load func(string) (*reliantv1.Workflow, error), maxDepth int) {
	var visit func(wf *reliantv1.Workflow, depth int, chain []string) bool
	visit = func(wf *reliantv1.Workflow, depth int, chain []string) bool {
		if depth > maxDepth {
			problems.add("%s runs sub-workflows %d deep (%s); a published workflow may go at most %d deep",
				rootName, depth, strings.Join(chain, " > "), maxDepth)
			return false
		}
		for _, n := range wf.GetNodes() {
			if inline := inlineOf(n); inline != nil {
				if !visit(inline, depth+1, append(chain, n.GetId())) {
					return false
				}
				continue
			}
			ref := refOf(n)
			if ref == "" {
				continue
			}
			if parsed, err := workflowref.Parse(ref); err == nil && parsed.Kind == workflowref.Builtin {
				continue // Reliant's own, not the bundle's: its depth is not the publisher's
			}
			key := workflowref.RefKey(ref)
			for _, seen := range chain {
				if seen == key {
					problems.add("%s runs itself through %s; a published workflow may not run in a cycle", rootName, strings.Join(append(chain, key), " > "))
					return false
				}
			}
			child, err := load(ref)
			if err != nil || child == nil {
				continue // the static gate reports it
			}
			if !visit(child, depth+1, append(chain, key)) {
				return false
			}
		}
		for _, lifecycle := range []*reliantv1.Workflow{wf.GetOnFailure(), wf.GetFinally()} {
			if lifecycle != nil && !visit(lifecycle, depth, chain) {
				return false
			}
		}
		return true
	}
	visit(root, 1, []string{workflowref.RefKey(rootName)})
}

// inlineOf is a workflow or loop node's inline body, nil when it has none.
func inlineOf(n *reliantv1.Node) *reliantv1.Workflow {
	switch n.GetType() {
	case model.NodeTypeWorkflow:
		return n.GetWorkflow().GetInline()
	case model.NodeTypeLoop:
		return n.GetLoop().GetInline()
	}
	return nil
}

// refOf is a workflow or loop node's literal ref, "" when it has none or it
// is a template.
func refOf(n *reliantv1.Node) string {
	var ref *reliantv1.CelString
	switch n.GetType() {
	case model.NodeTypeWorkflow:
		ref = n.GetWorkflow().GetRef()
	case model.NodeTypeLoop:
		ref = n.GetLoop().GetRef()
	default:
		return ""
	}
	if ref == nil || model.CelStringIsExpr(ref) {
		return ""
	}
	return strings.TrimSpace(model.CelStringRaw(ref))
}

// BundleHash is a bundle's content hash: sha256 over each workflow's and
// preset's project-relative path and content, in path order, length-prefixed.
// Two bundles with the same files hash the same whatever order they arrived
// in.
func BundleHash(workflows []projectconfig.StoredWorkflow, presets []projectconfig.StoredPreset) string {
	type entry struct{ path, content string }
	var entries []entry
	for _, w := range workflows {
		entries = append(entries, entry{w.RelativePath, w.YAMLContent})
	}
	for _, p := range presets {
		entries = append(entries, entry{p.RelativePath, p.YAMLContent})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	h := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(h, "%d:%s%d:%s", len(e.path), e.path, len(e.content), e.content)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// candidateProject stands for "no project" while a bundle is validated: the
// resolver serves the bundle as the project's catalog and nothing else.
const candidateProject = "published-workflow-candidate"

func candidateScope(p *Prepared) launch.Scope {
	// The bundle's hash keys the static gate's verdict cache, so two
	// candidates never share a verdict.
	return launch.Scope{ProjectID: candidateProject + ":" + p.Hash}
}

// candidateResolver serves a bundle being validated as the only workflows
// and presets there are: no account workflows or presets, no machine.
type candidateResolver struct {
	workflows string
	presets   *string
}

var _ launch.WorkflowResolver = (*candidateResolver)(nil)

func newCandidateResolver(p *Prepared) *candidateResolver {
	return &candidateResolver{workflows: p.WorkflowsJSON, presets: p.PresetsJSON}
}

func (r *candidateResolver) GetWorkflowDraftBySlug(context.Context, string, string) (*db.WorkflowDraft, error) {
	return nil, nil
}

func (r *candidateResolver) GetUsableWorkflowBySlug(context.Context, string, string) (*db.WorkflowDraft, error) {
	return nil, nil
}

func (r *candidateResolver) GetPresetBySlug(context.Context, string, string) (*db.Preset, error) {
	return nil, nil
}

func (r *candidateResolver) GetPresetBySlugAndProject(context.Context, string, string, string) (*db.Preset, error) {
	return nil, nil
}

func (r *candidateResolver) GetProjectWorkflowsJSON(context.Context, string) (*string, error) {
	s := r.workflows
	return &s, nil
}

func (r *candidateResolver) GetProjectPresetsJSON(context.Context, string) (*string, error) {
	return r.presets, nil
}

func (r *candidateResolver) GetProjectMachineWorkflowsJSON(context.Context, string, string) (*string, bool, error) {
	return nil, false, nil
}

func (r *candidateResolver) GetProjectMachinePresetsJSON(context.Context, string, string) (*string, bool, error) {
	return nil, false, nil
}

func (r *candidateResolver) GetPinnedProjectCatalog(context.Context, string) (*db.PinnedCatalog, bool, error) {
	return nil, false, nil
}

func (r *candidateResolver) WorkflowSourceDiagnostic(context.Context, string, string, string) (string, error) {
	return "", nil
}
