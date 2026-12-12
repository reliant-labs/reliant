// Copyright (c) 2025 Reliant Labs

package secretrequests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalkind"
	"github.com/reliant-labs/reliant/internal/connections/hostlist"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/secretasks"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// maxReason bounds a request's reason (control-plane's limit).
const maxReason = 1000

// environmentRef is an environment as a workflow declares it: "project/name"
// or an id (control-plane's resolve grammar).
var environmentRef = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,256}$`)

// FileInput is one request to file.
type FileInput struct {
	// UserID and OrgID are who asks, and in which organization: the run's
	// or chat's owner and its organization, never a value an agent supplies.
	UserID string
	OrgID  string
	// ChatID is where the card is raised; RunID the run that asked, if any.
	ChatID string
	RunID  string
	// ProjectID is the project the workflow's runs are in: the access
	// list's principal project.
	ProjectID string
	// Environment is "project/name" or a control-plane environment id.
	Environment string
	SecretName  string
	// Workflow is the workflow version asked for; WorkflowName is the name
	// its runs record (the access list's principal name).
	Workflow     core.GrantPrincipal
	WorkflowName string
	// Hosts are the hosts the secret may be sent to, 1 to 20.
	Hosts  []string
	Reason string
	// Kind is "grant" ("" is grant), "provide" or "mint"; Scopes and
	// TTLDays are a mint's.
	Kind    string
	Scopes  []string
	TTLDays uint32
	// OnlyIfMissing files nothing when the workflow already has what it
	// asks for (Filed.Satisfied).
	OnlyIfMissing bool
	// ToolCallID is the workflow tool call whose approved save files it,
	// recorded on the card (SecretRequestCard.tool_call_id).
	ToolCallID string
}

// Filed is a filed request.
type Filed struct {
	RequestID string
	// Satisfied is true when OnlyIfMissing found the workflow already has
	// what it asks for: nothing was filed and RequestID is empty.
	Satisfied bool
	// Created is false when an identical request was already pending.
	Created   bool
	Status    string
	ExpiresAt time.Time
}

// File files in at control-plane, raises its card (once per request: in
// in.ChatID, or with no chat when it is empty, which only the Inbox lists)
// and, for a new request, asks control-plane to email the organization's
// owners and admins. The card and the email are best effort: the request
// stands without them.
func (s *Service) File(ctx context.Context, in FileInput) (*Filed, error) {
	in.Environment = strings.TrimSpace(in.Environment)
	in.Reason = strings.TrimSpace(in.Reason)
	switch {
	case in.UserID == "" || in.OrgID == "":
		return nil, svcerr.FailedPrecondition("a secret request is made for a person in an organization; this chat has no organization")
	case !environmentRef.MatchString(in.Environment):
		return nil, svcerr.InvalidArgument("environment must be \"project/name\" or an environment id")
	case !stepsecrets.NamePattern.MatchString(in.SecretName):
		return nil, svcerr.InvalidArgument("secret_name must be a secret name (letters, digits and underscores)")
	case utf8.RuneCountInString(in.Reason) > maxReason:
		return nil, svcerr.InvalidArgument(fmt.Sprintf("reason must be at most %d characters", maxReason))
	case in.WorkflowName == "" || in.ProjectID == "":
		return nil, svcerr.InvalidArgument("a secret request names the workflow that will use it, in a project")
	case in.Kind != "" && in.Kind != secretasks.KindGrant && in.Kind != secretasks.KindProvide && in.Kind != secretasks.KindMint:
		return nil, svcerr.InvalidArgument(`kind must be "grant", "provide" or "mint"`)
	case in.Kind == secretasks.KindMint && len(in.Scopes) == 0:
		return nil, svcerr.InvalidArgument("a minted secret names at least one scope")
	case in.Kind != secretasks.KindMint && (len(in.Scopes) > 0 || in.TTLDays != 0):
		return nil, svcerr.InvalidArgument("only a minted secret names scopes and a lifetime")
	}
	if in.Kind == "" {
		in.Kind = secretasks.KindGrant
	}
	hosts, err := hostlist.Normalize(in.Hosts)
	if err != nil {
		return nil, svcerr.InvalidArgument("hosts: " + err.Error())
	}
	if len(hosts) == 0 {
		return nil, svcerr.InvalidArgument("hosts: name at least one host the secret may be sent to")
	}
	in.Hosts = hosts
	source, ref := principalRef(in.Workflow)
	if source == "" || ref == "" {
		return nil, svcerr.InvalidArgument("a secret request names one saved or project workflow")
	}

	token, err := s.token(ctx, in.UserID, in.OrgID)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Unavailable("could not file the request with the control plane; try again"), err)
	}
	req, created, err := s.deps.ControlPlane.RequestCredential(ctx, token, controlplane.CredentialRequestInput{
		EnvironmentRef: in.Environment,
		SecretName:     in.SecretName,
		Principal: controlplane.CredentialPrincipal{
			ProjectID: in.ProjectID, WorkflowName: in.WorkflowName, Source: source, Ref: ref,
			Digest: in.Workflow.Digest, Hosts: in.Hosts,
		},
<<<<<<< HEAD
		Reason:        in.Reason,
		RunID:         in.RunID,
		Kind:          in.Kind,
		Scopes:        in.Scopes,
		TTLDays:       in.TTLDays,
		OnlyIfMissing: in.OnlyIfMissing,
	})
	if errors.Is(err, controlplane.ErrCredentialSatisfied) {
		return &Filed{Satisfied: true}, nil
	}
=======
		Reason: in.Reason,
		RunID:  in.RunID,
	})
>>>>>>> refs/remotes/origin/main
	if err != nil {
		// control-plane's refusal is the caller's to read (an unknown
		// environment is NotFound, a malformed ask InvalidArgument).
		return nil, err
	}
	filed := &Filed{RequestID: req.ID, Created: created, Status: req.Status, ExpiresAt: req.ExpiresAt}
<<<<<<< HEAD
	if err := s.raiseCard(ctx, in, req); err != nil {
		s.log.WarnContext(ctx, "could not raise the card of a secret request", "request_id", req.ID, "error", err)
=======
	if in.ChatID != "" {
		if err := s.raiseCard(ctx, in, req); err != nil {
			s.log.WarnContext(ctx, "could not raise the card of a secret request", "request_id", req.ID, "error", err)
		}
>>>>>>> refs/remotes/origin/main
	}
	if created {
		if _, err := s.deps.ControlPlane.NotifyOrgCredentialRequested(ctx, controlplane.OrgCredentialRequestedNotice{
			OrgID: in.OrgID, RequestID: req.ID,
		}); err != nil {
			// The Inbox lists the request whether or not the email went.
			s.log.WarnContext(ctx, "could not email the admins about a secret request", "request_id", req.ID, "org_id", in.OrgID, "error", err)
		}
	}
	return filed, nil
}

// principalRef is p as control-plane's workflow_source and workflow_ref.
func principalRef(p core.GrantPrincipal) (source, ref string) {
	switch p.Source {
	case core.WorkflowSourceAccount:
		return core.WorkflowSourceAccount, p.WorkflowID
	case core.WorkflowSourceProject:
		return core.WorkflowSourceProject, p.Path
	}
	return "", ""
}

// raiseCard puts the request's card in in.ChatID, once per request: a card
// that is already there (this request was filed before) is left as it is.
<<<<<<< HEAD
// With no chat (a workflow enabled from its page) the card has none: only
// the Inbox of the organization's owners and admins lists it, which reads
// cards by organization, not by chat.
=======
>>>>>>> refs/remotes/origin/main
func (s *Service) raiseCard(ctx context.Context, in FileInput, req controlplane.CredentialRequest) error {
	entity := core.SecretRequestCardEntityPrefix + req.ID
	meta := core.SecretRequestCard{
		Kind: core.ApprovalKindSecretRequest, RequestID: req.ID, OrgID: in.OrgID,
		EnvironmentID: req.EnvironmentID, Environment: in.Environment, SecretName: in.SecretName,
<<<<<<< HEAD
		RequestKind: firstNonEmpty(req.Kind, in.Kind), Workflow: in.Workflow, WorkflowName: in.WorkflowName, Hosts: in.Hosts,
		Reason: in.Reason, RequestedBy: in.UserID, RunID: in.RunID, RequestedAt: req.CreatedAt, ExpiresAt: req.ExpiresAt,
		ToolCallID: in.ToolCallID,
	}
	if meta.RequestKind == secretasks.KindMint {
		meta.Scopes = in.Scopes
		if in.TTLDays > 0 {
			meta.TTL = fmt.Sprintf("%dd", in.TTLDays)
		}
=======
		RequestKind: req.Kind, Workflow: in.Workflow, WorkflowName: in.WorkflowName, Hosts: in.Hosts,
		Reason: in.Reason, RequestedBy: in.UserID, RunID: in.RunID, RequestedAt: req.CreatedAt, ExpiresAt: req.ExpiresAt,
>>>>>>> refs/remotes/origin/main
	}
	if meta.RequestedAt.IsZero() {
		meta.RequestedAt = s.now()
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	fields := map[string]any{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if in.RunID != "" {
		// The run that asked, so a client replaying the feed attributes the
		// card to it (db.AttributeApprovalUpdate).
		fields["workflow_id"] = in.RunID
	}
	if raw, err = json.Marshal(fields); err != nil {
		return err
	}
	metadata := string(raw)
	minRole := string(approvalkind.OrgAdmin)
	card := &core.Approval{
		ID: uuid.NewString(), ChatID: in.ChatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL),
		EntityID: entity, Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title: cardTitle(meta), Metadata: &metadata, CreatedAt: s.now(), MinRole: &minRole,
	}
	return s.deps.Tx.RunTx(ctx, txOptions, func(ctx context.Context) error {
		if existing, err := s.deps.Approvals.GetApprovalByEntityID(ctx, entity); err != nil || existing != nil {
			return err
		}
		if err := s.deps.Cards.CreateApproval(ctx, card); err != nil {
			return fmt.Errorf("create the secret request card: %w", err)
		}
<<<<<<< HEAD
		if in.ChatID == "" {
			return nil
		}
=======
>>>>>>> refs/remotes/origin/main
		if err := s.deps.Cards.UpdateChatUnread(ctx, in.ChatID, true, "approval_required"); err != nil {
			return fmt.Errorf("mark the chat unread: %w", err)
		}
		return s.announce(ctx, card, "pending", "")
	})
}

<<<<<<< HEAD
// announce tells the chat's feed the card's state; a card with no chat has
// no feed.
func (s *Service) announce(ctx context.Context, card *core.Approval, status, reason string) error {
	if card.ChatID == "" {
		return nil
	}
=======
// announce tells the chat's feed the card's state.
func (s *Service) announce(ctx context.Context, card *core.Approval, status, reason string) error {
>>>>>>> refs/remotes/origin/main
	update := map[string]any{
		"update_type": "approval", "id": card.ID, "approval_type": "tool_call", "entity_id": card.EntityID,
		"status": status, "title": card.Title, "created_at": card.CreatedAt.Format(time.RFC3339),
	}
	if status != "pending" {
		update["resolved_at"] = s.now().Format(time.RFC3339)
	}
	if reason != "" {
		update["denial_reason"] = reason
	}
	db.AttributeApprovalUpdate(update, card)
	if feed := db.SecretRequestCardFeed(card); feed != nil {
		update["secret_request"] = feed
	}
	data, err := json.Marshal(update)
	if err != nil {
		return err
	}
	return s.deps.Cards.CreateChatUpdate(ctx, card.ChatID, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_APPROVAL, card.ID, string(data))
}

// RefusalInput is a step's refused secret: the run, the ref control-plane
// said the workflow is not listed for, and the host the step sends to.
type RefusalInput struct {
	RunID string
	Ref   stepsecrets.Ref
	Host  string
}

// ErrNotRequestable is a refused run a request cannot be filed for: a
// builtin workflow, a run that recorded no source, or no host to pin.
var ErrNotRequestable = errors.New("secretrequests: this run's workflow cannot be granted a secret")

// FileRefusal files the request a refused step's secret needs: for the run's
// root workflow at the version it ran (its recorded closure digest), the
// secret and environment the step named, and the host it sends to, as the
// run's owner in the run's organization, with the card in the run's chat.
// Filing is idempotent at control-plane, so every refused run of the same
// version finds the one request.
func (s *Service) FileRefusal(ctx context.Context, in RefusalInput) (*Filed, error) {
	if s.deps.Sources == nil || in.RunID == "" || in.Host == "" {
		return nil, ErrNotRequestable
	}
	run, err := s.deps.Runs.LoadWorkflow(ctx, in.RunID)
	if err != nil {
		return nil, err
	}
	if run == nil || run.OwnerUserID == nil || *run.OwnerUserID == "" || run.OrgID == nil || *run.OrgID == "" || run.WorkflowName == "" {
		return nil, ErrNotRequestable
	}
	chat, err := s.deps.Chats.GetChat(ctx, run.ChatID)
	if err != nil {
		return nil, err
	}
	if chat == nil || chat.ProjectID == "" {
		return nil, ErrNotRequestable
	}
	src, err := s.deps.Sources.GetRunWorkflowSource(ctx, in.RunID)
	if err != nil {
		return nil, err
	}
	if src == nil || src.Root.ClosureDigest == "" {
		return nil, ErrNotRequestable
	}
	owner := *run.OwnerUserID
	p := core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Digest: src.Root.ClosureDigest}
	switch workflowref.Source(src.Root.Source) {
	case workflowref.SourceProject:
		if src.Root.Path == "" {
			return nil, ErrNotRequestable
		}
		p.Source, p.ProjectID, p.Path = core.WorkflowSourceProject, chat.ProjectID, workflowref.ProjectRelative(src.Root.Path)
	case workflowref.SourceUser:
		if s.deps.Drafts == nil {
			return nil, ErrNotRequestable
		}
		d, err := s.deps.Drafts.FindWorkflowDraftBySlug(ctx, owner, workflowref.Slug(src.Root.Ref))
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, ErrNotRequestable
		}
		p.Source, p.WorkflowID = core.WorkflowSourceAccount, d.ID
	default:
		return nil, ErrNotRequestable
	}
	return s.File(ctx, FileInput{
		UserID: owner, OrgID: *run.OrgID, ChatID: run.ChatID, RunID: in.RunID, ProjectID: chat.ProjectID,
		Environment: in.Ref.Environment, SecretName: in.Ref.Name,
		Workflow: p, WorkflowName: run.WorkflowName, Hosts: []string{in.Host},
		Reason: "Filed by the workflow when the secret was refused to its step: the workflow is not on the secret's access list.",
	})
}
