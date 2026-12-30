package db

import (
	"encoding/json"

	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// RunSourceKind is where a run's project definitions came from.
type RunSourceKind string

const (
	// RunSourceMachine is one machine's synced files: the run's machine, or
	// the one its trigger was admitted against.
	RunSourceMachine RunSourceKind = "machine"
	// RunSourceUnion is every machine's synced files, the newest push of each
	// file winning: a run with no machine, or on one that never synced the
	// project.
	RunSourceUnion RunSourceKind = "union"
	// RunSourceNone is a run with no project: it resolves builtins and its
	// owner's account workflows only.
	RunSourceNone RunSourceKind = "none"
	// RunSourcePublished is one version of a workflow published to the
	// org's catalog (internal/workflowcatalog): the run's root, children and
	// presets come from that version's bundle, with no machine involved.
	RunSourcePublished RunSourceKind = "published"
)

// RunPublishedVersion is the published workflow version a run is pinned to
// (RunSourcePublished).
type RunPublishedVersion struct {
	OrgID     string `json:"org_id"`
	Name      string `json:"name"`
	Version   int    `json:"version"`
	VersionID string `json:"version_id"`
	// BundleHash is the version's content hash (workflowcatalog.BundleHash).
	BundleHash string `json:"bundle_hash"`
}

// RunWorkflowSource is where a run's definitions come from (#1829 stage 1c),
// as the run's root load describes it and its "started" status records it:
// the catalog the load pinned, which every later load of the run (children,
// presets, loop bodies, a restart) reads. A root load that carries the run's
// pin (a continue-as-new successor, a restart from a checkpoint) records the
// same source again, which changes nothing; a successor that starts the
// definitions afresh (a late wake) pins anew and records its own. It is a
// copy of what the pin names, so it outlives the pinned snapshot.
//
// Later sources (a git commit, a published version) are new kinds; a reader
// that does not know a kind still reads its pin and root.
type RunWorkflowSource struct {
	Kind RunSourceKind `json:"kind"`
	// CatalogPin names the catalog snapshot every load of the run resolves
	// its project workflows and presets against (workflow_catalog_snapshots;
	// catalogpin.Service.PinProjectCatalog). Empty for RunSourceNone.
	CatalogPin string `json:"catalog_pin,omitempty"`
	// DaemonID is the machine whose files the catalog holds
	// (RunSourceMachine only).
	DaemonID string `json:"daemon_id,omitempty"`
	// Repos is the git state DaemonID's files were synced from, as the
	// machine reported it; nil when it reported none.
	Repos []projectconfig.SyncedRepoState `json:"repos,omitempty"`
	// Published is the catalog version the run is pinned to
	// (RunSourcePublished only).
	Published *RunPublishedVersion `json:"published,omitempty"`
	// Root is the definition the run's root ref resolved to.
	Root RunRootDefinition `json:"root"`
	// ApprovalDecider is the root definition's `approval.decider`
	// (Workflow.approval, Reliant Engine §4.4): "end_user", "org_member", or
	// "" when it declares none. It governs every approval of the run, and the
	// API reads it here when one is decided (store.RunApprovalDeciders).
	ApprovalDecider string `json:"approval_decider,omitempty"`
	// ShadowedChildren is set once a definition the run loaded after its root
	// (a ref child, a loop body, a router target) was a project file standing
	// in for a same-named account workflow. It is only ever set, by
	// store.MarkWorkflowShadowedChildren, and a re-recorded root keeps it.
	ShadowedChildren bool `json:"shadowed_children,omitempty"`
}

// The values of RunWorkflowSource.ApprovalDecider, and of a workflow's
// `approval.decider`.
const (
	// ApprovalDeciderEndUser is today's rules, and the default: the chat's
	// owner decides in the app, and an Engine run's end user through Engine.
	ApprovalDeciderEndUser = "end_user"
	// ApprovalDeciderOrgMember is a live member of the run's org, as a
	// person in the app; Engine refuses its end users.
	ApprovalDeciderOrgMember = "org_member"
)

// RunRootDefinition is the definition a run's root ref resolved to.
type RunRootDefinition struct {
	// Ref is the workflow ref the run started with.
	Ref string `json:"ref"`
	// Source is where it resolved: "builtin", "project" or "user"
	// (workflowref.Source).
	Source string `json:"source"`
	// Path is the project workflow's file, relative to the project root
	// (Source "project" only).
	Path string `json:"path,omitempty"`
	// ContentHash is config.DefinitionHash of the definition's raw bytes.
	ContentHash string `json:"content_hash,omitempty"`
	// Shadowed is the same-named definition the ref's precedence passed over
	// (workflowref.Resolved.Shadowed): "" when the root had no twin, nil when
	// the run recorded its source before this was recorded. A secret is
	// allowed to a workflow by name, so a run whose project file stands in
	// for a same-named account workflow is refused its secrets.
	Shadowed *string `json:"shadowed,omitempty"`
	// ClosureDigest is the digest of the root definition and every workflow
	// it runs, resolved from the run's catalog pin. Empty when it was not
	// computed, or cannot be (a sub-workflow chosen at run time).
	ClosureDigest string `json:"closure_digest,omitempty"`
}

// Encode is src as a run's workflows row stores it
// (store.RecordWorkflowSource).
func (src RunWorkflowSource) Encode() (string, error) {
	encoded, err := json.Marshal(src)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// DecodeRunWorkflowSource reads a run's stored workflow source
// (store.GetWorkflowSourceJSON); nil when the run recorded none (it started
// before runs recorded one).
func DecodeRunWorkflowSource(raw *string) (*RunWorkflowSource, error) {
	if raw == nil {
		return nil, nil
	}
	var src RunWorkflowSource
	if err := json.Unmarshal([]byte(*raw), &src); err != nil {
		return nil, err
	}
	return &src, nil
}
