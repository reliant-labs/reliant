// Copyright (c) 2025 Reliant Labs

// Package workflowcatalog is the published workflow catalog (#1829 stage 3a;
// Reliant Engine, dev-docs/design/reliant-engine.md §3.6 and §8.2): an org
// publishes a workflow by API as a bundle (its root, the child workflows it
// runs and the presets it applies), each publish is a new immutable version,
// and a run started from the catalog is pinned to one version for its whole
// life.
//
// A version is admitted by the same static gate as automation enable
// (launch.ResolveValidatedRunWorkflowOn) plus the untrusted-definition rules
// (Prepare). A run resolves "name", "name@v3" or "name@label" here (Resolve)
// to a catalog pin (db.PublishedCatalogPin) that launch.Spec.CatalogPin
// carries: the run's root, children and presets then come from the version's
// bundle (catalogpin.Service.GetPinnedProjectCatalog), with no machine and no catalog
// snapshot involved, and it records its source as "published"
// (db.RunSourcePublished). A newer version never changes a run in flight.
//
// Every method acts in one org: an app key's own, or the org a person names
// and is a live member of (Orgs). A version, label or name in another org is
// NotFound.
package workflowcatalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pkgconfig "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/workflow/definitionindex"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// Machine-readable reasons (x-forge-error-reason) of the catalog's refusals.
const (
	// ReasonInvalidWorkflow: the bundle failed the publish gate.
	ReasonInvalidWorkflow = "workflow_invalid"
	// ReasonVersionExists: the version named exists with other content;
	// versions are immutable.
	ReasonVersionExists = "workflow_version_exists"
	// ReasonVersionOutOfOrder: the version named is not the next one.
	ReasonVersionOutOfOrder = "workflow_version_out_of_order"
	// ReasonIdempotencyKeyReused: the key was used, within its window, for
	// another publish.
	ReasonIdempotencyKeyReused = "idempotency_key_reused"
	// ReasonCatalogLimit: an org or workflow limit was reached.
	ReasonCatalogLimit = "workflow_catalog_limit"
	// ReasonOrganizationRequired: the request acts in no organization.
	ReasonOrganizationRequired = "organization_required"
	// ReasonVersionDeprecated: the version is deprecated, so it cannot be
	// labelled.
	ReasonVersionDeprecated = "workflow_version_deprecated"
)

// IdempotencyWindow is how long a publish's idempotency key replays it.
const IdempotencyWindow = 24 * time.Hour

const (
	maxIdempotencyKeyLen = 255
	maxDescriptionLen    = 1024
	maxReasonLen         = 1024
	// DefaultPageSize and MaxPageSize bound List.
	DefaultPageSize = 50
	MaxPageSize     = 200
)

// Deps holds dependencies for the workflowcatalog package.
//
// Workflows, Versions, Labels and Tx are required: New refuses a nil one.
// Orgs is nil on a deployment with no orgs, where every method is refused
// (the catalog belongs to an organization).
type Deps struct {
	// forge:optional-dep
	Logger *slog.Logger
	// forge:optional-dep
	Config *pkgconfig.Config
	// Workflows, Versions, Labels and Tx are the catalog's stores. New
	// refuses a nil one, and the service reads only the copies New checked,
	// so an unwired instance is never built.
	// forge:optional-dep
	Workflows Workflows
	// forge:optional-dep
	Versions Versions
	// forge:optional-dep
	Labels Labels
	// forge:optional-dep
	Tx Transactor
	// forge:optional-dep
	Orgs Orgs
	// OrgConnections checks, at publish, the connections a bundle names for
	// its agents' integration tools. Nil leaves them to the run, which never
	// falls back from an unusable one.
	// forge:optional-dep
	OrgConnections OrgConnections
	// OrgGitHubApps lists an org's linked GitHub App installations, for a
	// bundle that names one. Nil (self-hosted) refuses such a name.
	// forge:optional-dep
	OrgGitHubApps OrgGitHubApps
}

//forge:contract
type service struct {
	deps   Deps
	limits Limits
	// The stores, checked non-nil by New.
	workflows Workflows
	versions  Versions
	labels    Labels
	tx        Transactor
}

// New creates a catalog service over deps, under DefaultLimits.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Workflows == nil || deps.Versions == nil || deps.Labels == nil || deps.Tx == nil {
		return nil, errors.New("workflowcatalog: Deps.Workflows, Versions, Labels and Tx are required")
	}
	return &service{
		deps: deps, limits: defaultLimits,
		workflows: deps.Workflows, versions: deps.Versions, labels: deps.Labels, tx: deps.Tx,
	}, nil
}

// PublishRequest is one publish.
type PublishRequest struct {
	// OrgID is the org to publish in; "" is the caller's acting org.
	OrgID string
	// Name names the bundle's root workflow; "" when it holds one.
	Name   string
	Bundle Bundle
	// IdempotencyKey, when set, makes a retry within IdempotencyWindow
	// return the version the first attempt published.
	IdempotencyKey string
	// Version, when set, is the version this publish must be: the next one
	// (it then fails if another publish took it), or an existing one with
	// exactly this content (a no-op).
	Version int
	// Promote names labels to point at the published version.
	Promote     []string
	Description string
}

// PublishResult is what a publish did.
type PublishResult struct {
	Version *core.PublishedWorkflowVersion
	// Created is false when the publish returned an existing version: an
	// idempotent replay, or content identical to the newest version's.
	Created bool
	// Labels are the labels that point at Version after the publish.
	Labels []string
}

// Validation is the publish gate's verdict on a bundle, without publishing.
type Validation struct {
	// Name is the catalog name the bundle would publish as ("" when it
	// could not be told).
	Name                string
	BundleHash          string
	SizeBytes           int
	MachineRequirements []string
	// Problems are why it would be refused; empty when it would publish.
	Problems []string
}

// WorkflowSummary is one published workflow, for a list.
type WorkflowSummary struct {
	Workflow *core.PublishedWorkflow
	// Newest is the version a bare name resolves to; nil when every
	// version is deprecated.
	Newest *core.PublishedWorkflowVersion
	Labels []*core.PublishedWorkflowLabel
}

// VersionDetail is one version, as GetWorkflow answers it.
type VersionDetail struct {
	Version *core.PublishedWorkflowVersion
	// Bundle is the version's files, as they were published.
	Bundle Bundle
	// Labels are the labels that point at it.
	Labels []string
	// LatestVersion is the workflow's newest version number.
	LatestVersion int
}

// Resolved is a catalog ref resolved to the version a run is pinned to.
type Resolved struct {
	OrgID   string
	Name    string
	Version int
	// Label is the label the ref resolved through; "" for a bare name or a
	// version.
	Label      string
	VersionID  string
	BundleHash string
	// CatalogPin is what launch.Spec.CatalogPin carries for the run
	// (db.PublishedCatalogPin).
	CatalogPin string
	// RootRef is the workflow ref the run starts (launch.Spec.Workflow):
	// the root's name, resolved within the bundle.
	RootRef string
	// Deprecated is true for a deprecated version named explicitly or by a
	// label: it runs, and the caller may warn.
	Deprecated bool
	// MachineRequirements is what the run needs a machine for; empty when
	// it can run with none (launch.Spec.NoMachine).
	MachineRequirements []string
}

// Resolver is the run-start seam: what an engine StartRun calls to pin a
// published version before launching. Service satisfies it.
type Resolver interface {
	// Resolve resolves ref ("name", "name@v3", "name@label") in the org the
	// caller acts in (orgID as Publish takes it).
	Resolve(ctx context.Context, userID, orgID, ref string) (*Resolved, error)
}

var _ Resolver = (*service)(nil)

// actingOrg is the org the request acts in; there must be one.
func (s *service) actingOrg(ctx context.Context, userID, requested string) (string, error) {
	if userID == "" {
		return "", svcerr.Unauthenticated("sign in to use the workflow catalog")
	}
	if s.deps.Orgs == nil {
		return "", svcerr.WithReason(svcerr.FailedPrecondition(
			"the workflow catalog belongs to an organization, and this deployment has none"), ReasonOrganizationRequired)
	}
	org, err := s.deps.Orgs.ActingOrg(ctx, userID, requested)
	if err != nil {
		return "", err
	}
	if org == "" {
		return "", svcerr.WithReason(svcerr.FailedPrecondition(
			"the workflow catalog belongs to an organization: name one (org_id), or use an app key of one"), ReasonOrganizationRequired)
	}
	return org, nil
}

// Publish publishes a bundle as the next version of its root workflow.
func (s *service) Publish(ctx context.Context, userID string, req PublishRequest) (*PublishResult, error) {
	org, err := s.actingOrg(ctx, userID, req.OrgID)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(req.IdempotencyKey)
	switch {
	case len(key) > maxIdempotencyKeyLen:
		return nil, svcerr.InvalidArgument(fmt.Sprintf("idempotency_key is longer than %d characters", maxIdempotencyKeyLen))
	case len(req.Description) > maxDescriptionLen:
		return nil, svcerr.InvalidArgument(fmt.Sprintf("description is longer than %d characters", maxDescriptionLen))
	case req.Version < 0:
		return nil, svcerr.InvalidArgument("version must not be negative")
	}
	labels, err := distinctLabels(req.Promote)
	if err != nil {
		return nil, err
	}
	prepared, err := Prepare(ctx, req.Name, req.Bundle, s.limits)
	if err != nil {
		return nil, gateError(err)
	}
	named, err := s.checkNamedConnections(ctx, userID, org, prepared)
	if err != nil {
		return nil, err
	}
	if len(named) > 0 {
		return nil, gateError(&Problems{List: named})
	}

	var out *PublishResult
	now := time.Now().UTC()
	err = s.tx.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		out = nil
		if err := s.workflows.LockPublishedWorkflowOrg(ctx, org); err != nil {
			return err
		}
		if key != "" {
			prior, err := s.versions.FindPublishedWorkflowVersionByIdempotencyKey(ctx, org, key, now.Add(-IdempotencyWindow))
			if err != nil {
				return err
			}
			if prior != nil {
				if prior.Name != prepared.Name || prior.BundleHash != prepared.Hash {
					return svcerr.WithReason(svcerr.AlreadyExists(fmt.Sprintf(
						"idempotency key %q already published %s@v%d (version id %s) with other content; use a new key",
						key, prior.Name, prior.Version, prior.ID)), ReasonIdempotencyKeyReused)
				}
				// A replay returns the original result and changes nothing.
				pointing, err := s.labelsOf(ctx, org, prior.Name, prior.Version)
				if err != nil {
					return err
				}
				out = &PublishResult{Version: prior, Labels: pointing}
				return nil
			}
		}

		wf, created, err := s.workflows.LockPublishedWorkflow(ctx, org, prepared.Name, userID)
		if err != nil {
			return err
		}
		if created || wf.LatestVersion == 0 {
			n, err := s.workflows.CountPublishedWorkflows(ctx, org)
			if err != nil {
				return err
			}
			if n >= s.limits.MaxWorkflowsPerOrg {
				return limitError(fmt.Sprintf("this organization has published %d workflows, the most it may", n))
			}
		}

		existing, err := s.existingVersion(ctx, org, prepared, wf.LatestVersion, req.Version)
		if err != nil {
			return err
		}
		version := existing
		if version == nil {
			if wf.LatestVersion >= s.limits.MaxVersionsPerWorkflow {
				return limitError(fmt.Sprintf("workflow %q has %d versions, the most one workflow may", prepared.Name, wf.LatestVersion))
			}
			version = &core.PublishedWorkflowVersion{
				ID: uuid.NewString(), OrgID: org, Name: prepared.Name, Version: wf.LatestVersion + 1,
				BundleHash: prepared.Hash, WorkflowsJSON: prepared.WorkflowsJSON, PresetsJSON: prepared.PresetsJSON,
				MachineRequirements: prepared.MachineRequirements, SizeBytes: prepared.Size,
				Description: req.Description, IdempotencyKey: key, PublishedBy: userID, CreatedAt: now,
			}
			if err := s.versions.InsertPublishedWorkflowVersion(ctx, version); err != nil {
				return err
			}
			if err := s.workflows.SetPublishedWorkflowLatestVersion(ctx, org, prepared.Name, version.Version); err != nil {
				return err
			}
		}
		// The key names the version this publish returns, created or found:
		// a retry after a newer version was published still returns it.
		if key != "" {
			if err := s.versions.RecordPublishedWorkflowPublishKey(ctx, org, key, version.ID, now, now.Add(-IdempotencyWindow)); err != nil {
				return err
			}
		}
		if len(labels) > 0 {
			if version.Deprecated() {
				return deprecatedError(version)
			}
			if err := s.setLabels(ctx, org, prepared.Name, labels, version.Version, userID, now); err != nil {
				return err
			}
		}
		pointing, err := s.labelsOf(ctx, org, prepared.Name, version.Version)
		if err != nil {
			return err
		}
		out = &PublishResult{Version: version, Created: existing == nil, Labels: pointing}
		return nil
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to publish the workflow"))
	}
	if out.Created {
		s.logger().InfoContext(ctx, "[workflowcatalog] published", "org_id", org, "name", out.Version.Name,
			"version", out.Version.Version, "bundle_hash", out.Version.BundleHash, "user_id", userID)
	}
	return out, nil
}

// existingVersion is the version a publish returns without creating one:
// the version it named, when that exists with this content, or the newest
// version, when no version was named and it holds exactly this content and
// is not deprecated. nil means publish the next version. A named version
// that exists with other content, or that is not the next, is refused.
func (s *service) existingVersion(ctx context.Context, org string, p *Prepared, latest, named int) (*core.PublishedWorkflowVersion, error) {
	if named > 0 {
		if named > latest {
			if named != latest+1 {
				return nil, svcerr.WithReason(svcerr.FailedPrecondition(fmt.Sprintf(
					"version %d cannot be published: the next version of %q is %d", named, p.Name, latest+1)), ReasonVersionOutOfOrder)
			}
			return nil, nil
		}
		v, err := s.versions.GetPublishedWorkflowVersion(ctx, org, p.Name, named)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, fmt.Errorf("version %d of %q is missing below its latest version %d", named, p.Name, latest)
		}
		if v.BundleHash != p.Hash {
			return nil, svcerr.WithReason(svcerr.AlreadyExists(fmt.Sprintf(
				"%s@v%d (version id %s) already exists with other content, and a version never changes: publish it as a new version",
				p.Name, named, v.ID)), ReasonVersionExists)
		}
		return v, nil
	}
	if latest == 0 {
		return nil, nil
	}
	newest, err := s.versions.GetPublishedWorkflowVersion(ctx, org, p.Name, latest)
	if err != nil {
		return nil, err
	}
	if newest != nil && !newest.Deprecated() && newest.BundleHash == p.Hash {
		return newest, nil
	}
	return nil, nil
}

// Validate runs the publish gate over a bundle without publishing it.
func (s *service) Validate(ctx context.Context, userID, orgID, name string, bundle Bundle) (*Validation, error) {
	org, err := s.actingOrg(ctx, userID, orgID)
	if err != nil {
		return nil, err
	}
	prepared, err := Prepare(ctx, name, bundle, s.limits)
	if err != nil {
		var problems *Problems
		if errors.As(err, &problems) {
			return &Validation{Problems: problems.List}, nil
		}
		return nil, gateError(err)
	}
	named, err := s.checkNamedConnections(ctx, userID, org, prepared)
	if err != nil {
		return nil, err
	}
	if len(named) > 0 {
		return &Validation{Problems: named}, nil
	}
	return &Validation{
		Name: prepared.Name, BundleHash: prepared.Hash, SizeBytes: prepared.Size,
		MachineRequirements: prepared.MachineRequirements,
	}, nil
}

// List lists the org's published workflows by name, after pageToken (the
// last name of the previous page).
func (s *service) List(ctx context.Context, userID, orgID, pageToken string, pageSize int) ([]*WorkflowSummary, string, error) {
	org, err := s.actingOrg(ctx, userID, orgID)
	if err != nil {
		return nil, "", err
	}
	switch {
	case pageSize <= 0:
		pageSize = DefaultPageSize
	case pageSize > MaxPageSize:
		pageSize = MaxPageSize
	}
	workflows, err := s.workflows.ListPublishedWorkflows(ctx, org, pageToken, pageSize+1)
	if err != nil {
		return nil, "", svcerr.WrapOr(err, svcerr.Internal("failed to list published workflows"))
	}
	next := ""
	if len(workflows) > pageSize {
		workflows = workflows[:pageSize]
		next = workflows[pageSize-1].Name
	}
	out := make([]*WorkflowSummary, 0, len(workflows))
	for _, w := range workflows {
		newest, err := s.versions.GetNewestActivePublishedWorkflowVersion(ctx, org, w.Name)
		if err != nil {
			return nil, "", svcerr.WrapOr(err, svcerr.Internal("failed to list published workflows"))
		}
		labels, err := s.labels.ListPublishedWorkflowLabels(ctx, org, w.Name)
		if err != nil {
			return nil, "", svcerr.WrapOr(err, svcerr.Internal("failed to list published workflows"))
		}
		out = append(out, &WorkflowSummary{Workflow: w, Newest: newest, Labels: labels})
	}
	return out, next, nil
}

// Get is one version of a published workflow, with its bundle: ref is
// "name" (the version a bare name resolves to), "name@v3" or "name@label".
func (s *service) Get(ctx context.Context, userID, orgID, ref string) (*VersionDetail, error) {
	org, err := s.actingOrg(ctx, userID, orgID)
	if err != nil {
		return nil, err
	}
	parsed, err := ParseRef(ref)
	if err != nil {
		return nil, svcerr.InvalidArgument(err.Error())
	}
	v, _, err := s.resolveVersion(ctx, org, parsed, true)
	if err != nil {
		return nil, err
	}
	bundle, err := BundleOf(v)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the published workflow"))
	}
	labels, err := s.labelsOf(ctx, org, v.Name, v.Version)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the published workflow"))
	}
	wf, err := s.workflows.GetPublishedWorkflow(ctx, org, v.Name)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the published workflow"))
	}
	latest := v.Version
	if wf != nil {
		latest = wf.LatestVersion
	}
	return &VersionDetail{Version: v, Bundle: bundle, Labels: labels, LatestVersion: latest}, nil
}

// Deprecate deprecates a version: a bare name no longer resolves to it, and
// it can no longer be labelled. It still runs when named explicitly or by a
// label already pointing at it, and every run pinned to it keeps running.
// Deprecating a deprecated version is a no-op.
func (s *service) Deprecate(ctx context.Context, userID, orgID, name string, version int, reason string) (*core.PublishedWorkflowVersion, error) {
	org, err := s.actingOrg(ctx, userID, orgID)
	if err != nil {
		return nil, err
	}
	if err := ValidateName(name); err != nil {
		return nil, svcerr.InvalidArgument(err.Error())
	}
	if version < 1 {
		return nil, svcerr.InvalidArgument("version must be at least 1")
	}
	if len(reason) > maxReasonLen {
		return nil, svcerr.InvalidArgument(fmt.Sprintf("reason is longer than %d characters", maxReasonLen))
	}
	if _, err := s.versions.DeprecatePublishedWorkflowVersion(ctx, org, name, version, userID, reason, time.Now().UTC()); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to deprecate the version"))
	}
	v, err := s.versions.GetPublishedWorkflowVersion(ctx, org, name, version)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to deprecate the version"))
	}
	if v == nil {
		return nil, svcerr.NotFound("workflow version")
	}
	return v, nil
}

// Promote points label at a version of a published workflow, moving it from
// any version it pointed at. previous is that version, 0 when the label is
// new.
func (s *service) Promote(ctx context.Context, userID, orgID, name string, version int, label string) (previous int, err error) {
	org, err := s.actingOrg(ctx, userID, orgID)
	if err != nil {
		return 0, err
	}
	if err := ValidateName(name); err != nil {
		return 0, svcerr.InvalidArgument(err.Error())
	}
	if err := ValidateLabel(label); err != nil {
		return 0, svcerr.InvalidArgument(err.Error())
	}
	if version < 1 {
		return 0, svcerr.InvalidArgument("version must be at least 1")
	}
	err = s.tx.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, _, err := s.lockExisting(ctx, org, name, userID); err != nil {
			return err
		}
		v, err := s.versions.GetPublishedWorkflowVersion(ctx, org, name, version)
		if err != nil {
			return err
		}
		if v == nil {
			return svcerr.NotFound("workflow version")
		}
		if v.Deprecated() {
			return deprecatedError(v)
		}
		previous = 0
		prev, err := s.labels.GetPublishedWorkflowLabel(ctx, org, name, label)
		if err != nil {
			return err
		}
		if prev != nil {
			previous = prev.Version
		}
		return s.setLabels(ctx, org, name, []string{label}, version, userID, time.Now().UTC())
	})
	if err != nil {
		return 0, svcerr.WrapOr(err, svcerr.Internal("failed to promote the version"))
	}
	return previous, nil
}

// lockExisting locks a published workflow that must already exist (a
// version of it was published): NotFound otherwise, so a name of another
// org's is indistinguishable from one never published.
func (s *service) lockExisting(ctx context.Context, org, name, userID string) (*core.PublishedWorkflow, bool, error) {
	wf, err := s.workflows.GetPublishedWorkflow(ctx, org, name)
	if err != nil {
		return nil, false, err
	}
	if wf == nil {
		return nil, false, svcerr.NotFound("published workflow")
	}
	return s.workflows.LockPublishedWorkflow(ctx, org, name, userID)
}

// Resolve resolves a catalog ref to the version a run is pinned to: "name"
// is the newest version that is not deprecated, "name@v3" that version,
// "name@label" the version the label points at. A ref that names nothing in
// the org is NotFound.
func (s *service) Resolve(ctx context.Context, userID, orgID, ref string) (*Resolved, error) {
	org, err := s.actingOrg(ctx, userID, orgID)
	if err != nil {
		return nil, err
	}
	parsed, err := ParseRef(ref)
	if err != nil {
		return nil, svcerr.InvalidArgument(err.Error())
	}
	v, label, err := s.resolveVersion(ctx, org, parsed, false)
	if err != nil {
		return nil, err
	}
	return &Resolved{
		OrgID: org, Name: v.Name, Version: v.Version, Label: label, VersionID: v.ID, BundleHash: v.BundleHash,
		CatalogPin: db.PublishedCatalogPin(v.ID), RootRef: v.Name,
		Deprecated: v.Deprecated(), MachineRequirements: v.MachineRequirements,
	}, nil
}

// resolveVersion is the version parsed names in org, and the label it went
// through. A bare name whose every version is deprecated resolves to the
// newest one only when anyVersion (a read, not a run start).
func (s *service) resolveVersion(ctx context.Context, org string, ref Ref, anyVersion bool) (*core.PublishedWorkflowVersion, string, error) {
	var (
		v   *core.PublishedWorkflowVersion
		err error
	)
	switch {
	case ref.Version > 0:
		v, err = s.versions.GetPublishedWorkflowVersion(ctx, org, ref.Name, ref.Version)
	case ref.Label != "":
		var l *core.PublishedWorkflowLabel
		l, err = s.labels.GetPublishedWorkflowLabel(ctx, org, ref.Name, ref.Label)
		if err == nil && l != nil {
			v, err = s.versions.GetPublishedWorkflowVersion(ctx, org, ref.Name, l.Version)
		}
	default:
		v, err = s.versions.GetNewestActivePublishedWorkflowVersion(ctx, org, ref.Name)
		if err == nil && v == nil && anyVersion {
			var wf *core.PublishedWorkflow
			if wf, err = s.workflows.GetPublishedWorkflow(ctx, org, ref.Name); err == nil && wf != nil {
				v, err = s.versions.GetPublishedWorkflowVersion(ctx, org, ref.Name, wf.LatestVersion)
			}
		}
	}
	if err != nil {
		return nil, "", svcerr.WrapOr(err, svcerr.Internal("failed to read the workflow catalog"))
	}
	if v == nil {
		if ref.Version == 0 && ref.Label == "" {
			if wf, err := s.workflows.GetPublishedWorkflow(ctx, org, ref.Name); err == nil && wf != nil {
				return nil, "", svcerr.FailedPrecondition(fmt.Sprintf(
					"every version of %q is deprecated: name a version (%s@v%d) or a label", ref.Name, ref.Name, wf.LatestVersion))
			}
		}
		return nil, "", svcerr.NotFound("published workflow " + ref.String())
	}
	return v, ref.Label, nil
}

// labelsOf is the labels pointing at one version, sorted.
func (s *service) labelsOf(ctx context.Context, org, name string, version int) ([]string, error) {
	labels, err := s.labels.ListPublishedWorkflowLabels(ctx, org, name)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range labels {
		if l.Version == version {
			out = append(out, l.Label)
		}
	}
	sort.Strings(out)
	return out, nil
}

// setLabels points labels at version, within the workflow's label limit.
func (s *service) setLabels(ctx context.Context, org, name string, labels []string, version int, by string, at time.Time) error {
	existing, err := s.labels.ListPublishedWorkflowLabels(ctx, org, name)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, l := range existing {
		have[l.Label] = true
	}
	for _, l := range labels {
		have[l] = true
	}
	if len(have) > s.limits.MaxLabelsPerWorkflow {
		return limitError(fmt.Sprintf("workflow %q would have %d labels; at most %d", name, len(have), s.limits.MaxLabelsPerWorkflow))
	}
	for _, l := range labels {
		if _, err := s.labels.SetPublishedWorkflowLabel(ctx, org, name, l, version, by, at); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) logger() *slog.Logger {
	if s.deps.Logger != nil {
		return s.deps.Logger
	}
	return slog.Default()
}

// distinctLabels validates promote labels and drops repeats, in order.
func distinctLabels(in []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, l := range in {
		l = strings.TrimSpace(l)
		if err := ValidateLabel(l); err != nil {
			return nil, svcerr.InvalidArgument(err.Error())
		}
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out, nil
}

// gateError is the publish gate's error as it crosses the API.
func gateError(err error) error {
	var problems *Problems
	if errors.As(err, &problems) {
		return svcerr.WithReason(svcerr.InvalidArgument(problems.Error()), ReasonInvalidWorkflow)
	}
	return svcerr.WrapOr(err, svcerr.Internal("failed to validate the workflow"))
}

func limitError(detail string) error {
	return svcerr.WithReason(svcerr.ResourceExhausted(detail), ReasonCatalogLimit)
}

func deprecatedError(v *core.PublishedWorkflowVersion) error {
	return svcerr.WithReason(svcerr.FailedPrecondition(fmt.Sprintf(
		"%s@v%d is deprecated, so no label can point at it", v.Name, v.Version)), ReasonVersionDeprecated)
}

// BundleOf is a version's files as they were published: workflow paths
// relative to .reliant/workflows, preset paths to .reliant/presets.
func BundleOf(v *core.PublishedWorkflowVersion) (Bundle, error) {
	workflowsJSON := v.WorkflowsJSON
	workflows, err := projectconfig.ParseStoredWorkflows(&workflowsJSON)
	if err != nil {
		return Bundle{}, err
	}
	presets, err := projectconfig.ParseStoredPresets(v.PresetsJSON)
	if err != nil {
		return Bundle{}, err
	}
	var b Bundle
	for _, w := range workflows {
		b.Workflows = append(b.Workflows, File{Path: strings.TrimPrefix(w.RelativePath, workflowref.Dir+"/"), Content: []byte(w.YAMLContent)})
	}
	for _, p := range presets {
		b.Presets = append(b.Presets, File{Path: strings.TrimPrefix(p.RelativePath, definitionindex.PresetsDir+"/"), Content: []byte(p.YAMLContent)})
	}
	return b, nil
}
