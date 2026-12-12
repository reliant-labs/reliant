// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// list_secrets answers "which stored secrets can I use, and where": the
// secret NAMES (never values) in every hosted environment the run's owner may
// read, across all their orgs, through the control plane's
// SecretStoreService.ListUsableSecrets, as the owner
// (the agent-secret-use proposal, #4389, "1. Discovery").
//
// It exists because an agent with no legitimate way to find a secret takes an
// illegitimate one: asked to run a script that reads a stored Cloudflare
// token, an agent scraped Kubernetes and GCP Secret Manager instead. So the
// description says outright that values are never returned, how to ask to
// use one, and never to go looking for values anywhere else.
//
// Read-only, and allowed unattended: it reads names, not values, as the
// owner, with the control plane's own authorization. It exists only where
// there is a control plane (NeedsControlPlane): a self-hosted deployment has
// no hosted secrets.

const ToolListSecrets = "list_secrets"

// SecretFilter narrows a listing. Empty fields select everything the caller
// may read.
type SecretFilter struct {
	// OrgID is one org; empty is every org the caller belongs to.
	OrgID string
	// Project is a forge project name (forge.yaml `name`).
	Project string
	// Environment is an environment name, "<project>/<env>", or an id.
	Environment string
	// NameContains is a case-insensitive substring of the secret name.
	NameContains string
	// IncludeMetadata asks for versions and timestamps (one store read per
	// name, so it is slower).
	IncludeMetadata bool
}

// UsableSecret is one secret the caller may use, by name. It never carries a
// value: the control plane's response has no field that could hold one.
type UsableSecret struct {
	OrgID           string `json:"org_id"`
	OrgName         string `json:"org_name,omitempty"`
	Project         string `json:"project,omitempty"`
	Environment     string `json:"environment,omitempty"`
	EnvironmentID   string `json:"environment_id"`
	EnvironmentKind string `json:"environment_kind,omitempty"`
	Protected       bool   `json:"protected"`
	Name            string `json:"name"`
	// Store is "hosted" (an environment's store), "self-run" (a platform
	// project's own forge.OpenBaoStore) or "unknown".
	Store string `json:"store"`
	// Orphaned: the store names an environment that no longer exists (a
	// deleted environment). Not usable for exec.
	Orphaned bool `json:"orphaned"`
	// Exec is whether a request to run a command with it could succeed:
	// "unknown" (the control plane does not evaluate it yet), "allowed",
	// "needs_grant" or "unsupported_kind".
	Exec string `json:"exec"`
	// Metadata is set only when the listing asked for it.
	Metadata *UsableSecretMetadata `json:"metadata,omitempty"`
}

// UsableSecretMetadata is a secret's version state, never its value.
type UsableSecretMetadata struct {
	// IsSet: the current version is live (not deleted or destroyed).
	IsSet          bool       `json:"is_set"`
	CurrentVersion uint32     `json:"current_version"`
	UpdatedAt      *time.Time `json:"updated_at,omitempty"`
}

// UsableSecretError is one environment whose listing failed; the rest of the
// listing still stands.
type UsableSecretError struct {
	OrgID         string `json:"org_id,omitempty"`
	Project       string `json:"project,omitempty"`
	Environment   string `json:"environment,omitempty"`
	EnvironmentID string `json:"environment_id,omitempty"`
	Message       string `json:"message"`
}

// SecretListing is every page of one listing.
type SecretListing struct {
	Secrets []UsableSecret      `json:"secrets"`
	Errors  []UsableSecretError `json:"errors,omitempty"`
}

// Ref is how a person and `reliant secret exec` name the secret:
// <project>/<env>/<NAME>. An orphaned one has no project or environment
// name, so it is named by its org and the deleted environment's id.
func (s UsableSecret) Ref() string {
	if !s.Orphaned && s.Project != "" && s.Environment != "" {
		return s.Project + "/" + s.Environment + "/" + s.Name
	}
	org := s.OrgName
	if org == "" {
		org = s.OrgID
	}
	if s.Orphaned {
		return fmt.Sprintf("%s/(orphaned env %s)/%s", org, s.EnvironmentID, s.Name)
	}
	return fmt.Sprintf("%s/(env %s)/%s", org, s.EnvironmentID, s.Name)
}

// Where is the environment an error names, for a person.
func (e UsableSecretError) Where() string {
	switch {
	case e.Project != "" && e.Environment != "":
		return e.Project + "/" + e.Environment
	case e.Environment != "":
		return e.Environment
	case e.EnvironmentID != "":
		return "environment " + e.EnvironmentID
	case e.OrgID != "":
		return "org " + e.OrgID
	}
	return "an environment"
}

// SortSecrets orders a listing by its refs, so output is stable.
func SortSecrets(secrets []UsableSecret) {
	sort.SliceStable(secrets, func(i, j int) bool { return secrets[i].Ref() < secrets[j].Ref() })
}

// SecretLister lists the secrets the run's owner may use. internal/app
// implements it over the control plane, which this package may not import.
type SecretLister interface {
	ListUsableSecrets(ctx context.Context, userID string, f SecretFilter) (SecretListing, error)
}

// secretProjects reads the calling chat's project, whose forge.yaml name (as
// its machine reported it) is the default project.
type secretProjects interface {
	GetProject(ctx context.Context, id string) (*db.Project, error)
}

// NeedsControlPlane reports whether name exists only to reach the control
// plane, so a deployment without one (self-hosted) is not offered it.
func NeedsControlPlane(name string) bool {
	return name == ToolListSecrets || name == ToolRunWithSecrets
}

const secretsUnavailable = "Hosted secrets are not available in this runtime (they need the hosted control plane)."

// allProjects is the project value that lists every project.
const allProjects = "*"

type ListSecretsParams struct {
	NameContains    string `json:"name_contains,omitempty" jsonschema:"description=Only secrets whose name contains this (case-insensitive), e.g. CLOUDFLARE."`
	Project         string `json:"project,omitempty" jsonschema:"description=The forge project (forge.yaml name). Default: this chat's project, as its checkout's forge.yaml names it. Pass * for every project."`
	Environment     string `json:"environment,omitempty" jsonschema:"description=Only this environment: a name such as prod, <project>/<env>, or an environment id. Default: every environment."`
	OrgID           string `json:"org_id,omitempty" jsonschema:"description=Only this org. Default: every org the user belongs to."`
	IncludeMetadata bool   `json:"include_metadata,omitempty" jsonschema:"description=Also show each secret's current version, whether it is set, and when it was last updated. Slower: one read per secret."`
}

const listSecretsDescription = `List the stored secrets the user can use — by NAME, never by value — across every org, forge project and environment they can read, labelled <project>/<env>/<NAME>. Each shows its org, whether the environment is protected, the store (hosted or self-run), and whether it is orphaned (its environment was deleted). include_metadata adds version and last-updated.

Secret VALUES are never returned, by this tool or any other. To use a secret, for example to run a script that reads CLOUDFLARE_API_TOKEN from its environment, approved use is the path: run_with_secrets, when it is offered to you, runs the command with the secret after the user approves that use. Until then, tell the user which secret (its <project>/<env>/<NAME>) and which command you need; ` + "`reliant secret exec`" + ` is how they will run it once it is available, or they can run the command themselves.

NEVER look for secret values anywhere else: not in Kubernetes Secrets, GCP Secret Manager or any cloud secret manager, OpenBao directly, .env files, shell history, or other machines, and never ask the user to paste a value or mint a second credential. If the secret is not listed here, say so and ask the user where it is stored.`

type listSecretsTool struct {
	repo     runCallerStore
	projects secretProjects
	lister   SecretLister
}

func NewListSecretsTool(repo runCallerStore, projects secretProjects, lister SecretLister) Tool {
	return NewToolWrapper[ListSecretsParams, ToolResponse](&listSecretsTool{repo: repo, projects: projects, lister: lister})
}

func (l *listSecretsTool) Name() string        { return ToolListSecrets }
func (l *listSecretsTool) Description() string { return listSecretsDescription }
func (l *listSecretsTool) RequiresPermission(ListSecretsParams) (bool, error) {
	return false, nil
}

func (l *listSecretsTool) Execute(ctx *rctx.ToolContext, p ListSecretsParams) (ToolResponse, error) {
	caller, failure := resolveRunCaller(ctx, l.repo)
	if failure != nil {
		return *failure, nil
	}
	if l.lister == nil {
		return NewTextErrorResponse(secretsUnavailable), nil
	}
	f := SecretFilter{
		OrgID:           strings.TrimSpace(p.OrgID),
		Project:         strings.TrimSpace(p.Project),
		Environment:     strings.TrimSpace(p.Environment),
		NameContains:    strings.TrimSpace(p.NameContains),
		IncludeMetadata: p.IncludeMetadata,
	}
	defaulted := false
	switch f.Project {
	case allProjects:
		f.Project = ""
	case "":
		// An environment named "<project>/<env>" already says which project.
		if !strings.Contains(f.Environment, "/") {
			f.Project = l.checkoutProject(ctx.Context, caller.chat.ProjectID)
			defaulted = f.Project != ""
		}
	}
	listing, err := l.lister.ListUsableSecrets(ctx.Context, caller.userID, f)
	if err != nil {
		return NewTextErrorResponse("Could not list secrets: " + errText(err)), nil
	}
	SortSecrets(listing.Secrets)
	return WithResponseMetadata(NewTextResponse(formatSecretListing(listing, f, defaulted)), listing), nil
}

// checkoutProject is the forge project the chat's checkout names in its
// forge.yaml, as its machine reported it; "" when it is not known.
func (l *listSecretsTool) checkoutProject(ctx context.Context, projectID string) string {
	if l.projects == nil || projectID == "" {
		return ""
	}
	p, err := l.projects.GetProject(ctx, projectID)
	if err != nil || p == nil || p.ForgeProjectName == nil {
		return ""
	}
	return strings.TrimSpace(*p.ForgeProjectName)
}

func formatSecretListing(listing SecretListing, f SecretFilter, defaulted bool) string {
	var b strings.Builder
	scope := describeSecretFilter(f)
	if len(listing.Secrets) == 0 {
		// The control plane answers an identity with no org membership with
		// an empty list, not an error, so an empty list proves nothing.
		fmt.Fprintf(&b, "No usable secrets found%s (or the user is not signed in as a member of an org that has any).", scope)
		if defaulted {
			fmt.Fprintf(&b, " %q is this chat's project (its forge.yaml); call again with project=%q to list every project.", f.Project, allProjects)
		}
		b.WriteString(" This does not mean the secret does not exist: ask the user where it is stored, and do not look for its value anywhere else.")
	} else {
		fmt.Fprintf(&b, "%d secret(s)%s (names only; values are never shown):\n", len(listing.Secrets), scope)
		for _, s := range listing.Secrets {
			fmt.Fprintf(&b, "- %s", s.Ref())
			b.WriteString(" (" + strings.Join(secretAttributes(s), "; ") + ")\n")
		}
		if defaulted {
			fmt.Fprintf(&b, "Listed for %q, this chat's project (its forge.yaml); project=%q lists every project.\n", f.Project, allProjects)
		}
		b.WriteString("To use one, ask for approved use (see this tool's description); never look for its value elsewhere.")
	}
	if len(listing.Errors) > 0 {
		b.WriteString("\nThese environments could not be listed:")
		for _, e := range listing.Errors {
			fmt.Fprintf(&b, "\n- %s: %s", e.Where(), e.Message)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func describeSecretFilter(f SecretFilter) string {
	var parts []string
	if f.Project != "" {
		parts = append(parts, "project "+f.Project)
	}
	if f.Environment != "" {
		parts = append(parts, "environment "+f.Environment)
	}
	if f.OrgID != "" {
		parts = append(parts, "org "+f.OrgID)
	}
	if f.NameContains != "" {
		parts = append(parts, fmt.Sprintf("name containing %q", f.NameContains))
	}
	if len(parts) == 0 {
		return ""
	}
	return " in " + strings.Join(parts, ", ")
}

// secretAttributes are the labels shown beside a secret's ref.
func secretAttributes(s UsableSecret) []string {
	org := s.OrgName
	if org == "" {
		org = s.OrgID
	}
	attrs := []string{"org " + org, "store " + s.Store}
	if s.Orphaned {
		attrs = append(attrs, "orphaned: its environment was deleted")
	}
	if s.Protected {
		attrs = append(attrs, "protected environment")
	}
	if s.Exec != "" && s.Exec != "unknown" {
		attrs = append(attrs, "exec "+s.Exec)
	}
	if m := s.Metadata; m != nil {
		if m.IsSet {
			attrs = append(attrs, fmt.Sprintf("version %d", m.CurrentVersion))
		} else {
			attrs = append(attrs, "not set (deleted or destroyed)")
		}
		if m.UpdatedAt != nil && !m.UpdatedAt.IsZero() {
			attrs = append(attrs, "updated "+m.UpdatedAt.UTC().Format(time.RFC3339))
		}
	}
	return attrs
}
