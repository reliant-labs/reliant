// Copyright (c) 2026 Reliant Labs

// Package waits registers, reads and cancels waits: a chat parked by its
// agent (the wait_for tool) until a condition holds or a deadline passes
// (design: wait_for). It owns what a wait may be: the conditions it
// validates and normalizes, the caps it admits under, and the first
// evaluation, so a condition that already holds never waits. The scanner
// that checks open waits and the delivery of their results live elsewhere;
// both evaluate through internal/waits/conditions, and schedule through
// Schedule.
//
// Every read of the outside world is a read-only GitHub call as the chat's
// owner (conditions.GitHubReader), or a read of the chat's org's current
// releases from the control plane (conditions.ReleaseReader): a wait sees
// what its owner could see, and can change nothing.
//
// forge:provided because its GitHub reader is not a graph node: the worker
// builds the ghread.Reader over the TokenSource internal/app selects, and
// the wait tools build this service over it.
//
//forge:provided
package waits

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/mergequeue/ghport"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

// InitialEvalBudget bounds registration's reads of GitHub: resolving the
// repositories and the first evaluation. A first evaluation that runs out
// of it stores the wait unevaluated; the scanner checks it soon after.
const InitialEvalBudget = 10 * time.Second

// MaxCancelReason bounds a cancel's reason, in bytes; a longer one is cut.
const MaxCancelReason = 1 << 10

// Limits are the caps waits are admitted under. A zero field is
// DefaultLimits()'.
type Limits struct {
	// PerChat is the most open waits one chat may have.
	PerChat int
	// PerOrg is the most open waits one org's chats may have together.
	PerOrg int
	// MaxConditions is the most conditions one wait may have.
	MaxConditions int
	// MaxTimeout is the longest timeout a wait may have.
	MaxTimeout time.Duration
}

// DefaultLimits are the design's: 5 open waits per chat, 200 per org, 10
// conditions per wait, 14 days.
func DefaultLimits() Limits {
	return Limits{
		PerChat:       5,
		PerOrg:        200,
		MaxConditions: 10,
		MaxTimeout:    14 * 24 * time.Hour,
	}
}

func (l Limits) withDefaults() Limits {
	def := DefaultLimits()
	if l.PerChat <= 0 {
		l.PerChat = def.PerChat
	}
	if l.PerOrg <= 0 {
		l.PerOrg = def.PerOrg
	}
	if l.MaxConditions <= 0 {
		l.MaxConditions = def.MaxConditions
	}
	if l.MaxTimeout <= 0 {
		l.MaxTimeout = def.MaxTimeout
	}
	return l
}

// Deps holds dependencies for the waits package.
type Deps struct {
	// Store holds the waits.
	Store Store
	// Chats reads the chat a wait is registered in.
	Chats Chats
	// Threads reads the thread that asks to wait.
	Threads Threads
	// GitHub is every condition's read, as the chat's owner.
	GitHub conditions.GitHubReader
	// Releases reads an environment's current release in the chat's org
	// (release.contains); nil refuses those conditions.
	//
	// forge:optional-dep
	Releases conditions.ReleaseReader
	// Limits are the caps; zero fields are DefaultLimits()'.
	//
	// forge:optional-dep
	Limits Limits
	// Schedule decides a new wait's first check; zero is DefaultSchedule().
	//
	// forge:optional-dep
	Schedule Schedule
	// Now is the clock; nil is time.Now.
	//
	// forge:optional-dep
	Now func() time.Time
	// Rand is the scheduling jitter's source, in [0, 1); nil is
	// math/rand/v2.
	//
	// forge:optional-dep
	Rand func() float64
	// NewID mints a wait's id; nil is "w_" + a random UUID.
	//
	// forge:optional-dep
	NewID func() string
}

//forge:contract
type service struct {
	deps     Deps
	limits   Limits
	schedule Schedule
}

// New creates a new waits service instance.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	switch {
	case deps.Store == nil:
		return nil, svcerr.Internal("waits: Deps.Store is required")
	case deps.Chats == nil:
		return nil, svcerr.Internal("waits: Deps.Chats is required")
	case deps.Threads == nil:
		return nil, svcerr.Internal("waits: Deps.Threads is required")
	case deps.GitHub == nil:
		return nil, svcerr.Internal("waits: Deps.GitHub is required")
	}
	sched := deps.Schedule
	if sched == (Schedule{}) {
		sched = DefaultSchedule()
	}
	// Limits is a value: its zero fields are the defaults, never a nil.
	return &service{deps: deps, limits: deps.Limits.withDefaults(), schedule: sched}, nil // forge:optional-checked
}

// CreateInput is one wait_for call.
type CreateInput struct {
	// ChatID, ThreadID and ToolCallID are the calling run's: the server
	// sets them, never the model.
	ChatID     string
	ThreadID   string
	ToolCallID string
	// Request is the model's arguments.
	Request Request
	// ActingIdentity, Automation and Unattended are the calling run's
	// (its __acting_identity, __automation and __unattended inputs),
	// restored on the run the result resumes. The server sets them from
	// the run's context, never from the model's arguments.
	ActingIdentity string
	Automation     string
	Unattended     bool
}

// CreateResult is a registration's outcome.
type CreateResult struct {
	// Met is true when the conditions already held: nothing was stored, and
	// the agent should carry on.
	Met bool
	// Wait is the stored wait; nil when Met.
	Wait *core.Wait
	// Created is false when Wait is the one an earlier attempt of the same
	// tool call stored (an activity retry).
	Created bool
	// Mode, Conditions, States and Deadline are the wait's as normalized
	// and first evaluated.
	Mode       core.WaitMode
	Conditions []*reliantv1.WaitCondition
	States     []conditions.LeafState
	Deadline   time.Time
}

// Create registers a wait for the chat's main agent: validate and
// normalize the conditions, resolve their repositories as the chat's owner,
// evaluate them once, and store the wait under the open-wait caps unless
// they already hold. A retried tool call returns the wait the first attempt
// stored. Refusals are errors worded for the agent: InvalidArgument (a
// condition, or a pull request or commit it names that the owner cannot
// read), PermissionDenied (a repository the owner cannot read),
// FailedPrecondition (a sub-agent, an archived chat, GitHub not connected),
// ResourceExhausted (a cap), NotFound (the chat or thread), Unavailable
// (GitHub could not be read to resolve a repository).
func (s *service) Create(ctx context.Context, in CreateInput) (*CreateResult, error) {
	res, err := s.create(ctx, in)
	recordRegistration(in.Request, res, err)
	return res, err
}

func (s *service) create(ctx context.Context, in CreateInput) (*CreateResult, error) {
	if in.ChatID == "" || in.ThreadID == "" || in.ToolCallID == "" {
		return nil, svcerr.InvalidArgument("waits: chat, thread and tool call are required")
	}
	chat, err := s.deps.Chats.GetChat(ctx, in.ChatID)
	if errors.Is(err, core.ErrChatNotFound) {
		return nil, svcerr.NotFound("chat")
	}
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to read the chat"), err)
	}
	if chat.State == core.ChatStateArchived {
		return nil, errArchivedChat()
	}
	if err := s.mainThread(ctx, chat.ID, in.ThreadID); err != nil {
		return nil, err
	}
	existing, err := s.deps.Store.GetWaitByToolCall(ctx, in.ChatID, in.ToolCallID)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to read the wait"), err)
	}
	if existing != nil {
		return resultOf(existing, false)
	}

	now := s.now()
	p, err := parse(in.Request, s.limits, now)
	if err != nil {
		return nil, svcerr.InvalidArgument(err.Error())
	}
	owner := chat.UserID
	evalCtx, cancel := context.WithTimeout(ctx, InitialEvalBudget)
	defer cancel()
	if err := s.resolveRepositories(evalCtx, owner, p.leaves); err != nil {
		return nil, err
	}
	if p.title == "" {
		p.title = generateTitle(p.leaves)
	}
	orgID := deref(chat.OrgID)
	res := conditions.Evaluate(evalCtx, conditions.Env{Reader: s.deps.GitHub, Owner: owner, Now: now,
		OrgID: orgID, Releases: s.deps.Releases}, p.mode, p.leaves, nil)
	if res.Met {
		return &CreateResult{Met: true, Mode: p.mode, Conditions: p.leaves, States: res.States, Deadline: p.deadline}, nil
	}
	plan := CheckPlan{Now: now, Deadline: p.deadline, Conditions: p.leaves, States: res.States, Rand: s.deps.Rand}
	for i, evalErr := range res.Errors {
		if err := refusal(evalErr, p.leaves, i); err != nil {
			return nil, err
		}
		var rl *ghport.RateLimitError
		if errors.As(evalErr, &rl) && rl.Reset.After(plan.NotBefore) {
			plan.NotBefore = rl.Reset
		}
	}
	next := s.schedule.NextCheck(plan)
	condJSON, err := conditions.MarshalConditions(p.leaves)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to store the conditions"), err)
	}
	stateJSON, err := conditions.MarshalStates(res.States)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to store the conditions"), err)
	}
	w := &core.Wait{
		ID:             s.newID(),
		OrgID:          orgID,
		UserID:         owner,
		ChatID:         chat.ID,
		ThreadID:       in.ThreadID,
		ToolCallID:     in.ToolCallID,
		Title:          p.title,
		Mode:           p.mode,
		Conditions:     condJSON,
		LeafState:      stateJSON,
		ResumeNote:     p.resumeNote,
		Deadline:       p.deadline,
		State:          core.WaitOpen,
		NextCheckAt:    &next,
		ActingIdentity: in.ActingIdentity,
		Automation:     in.Automation,
		Unattended:     in.Unattended,
	}
	if res.Err != nil {
		w.LastError, w.Degraded = res.Err.Error(), conditions.DegradedReason(res.Err)
	}
	adm, err := s.deps.Store.AdmitWait(ctx, w, watches(p.leaves), core.WaitCaps{PerChat: s.limits.PerChat, PerOrg: s.limits.PerOrg})
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to store the wait"), err)
	}
	if adm.Archived {
		// Archived while the conditions were being evaluated.
		return nil, errArchivedChat()
	}
	switch adm.Exceeded {
	case core.WaitCapChat:
		return nil, svcerr.ResourceExhausted(fmt.Sprintf(
			"this chat already has %d open waits, the most one chat may have; cancel one (cancel_wait) or combine conditions into one wait", adm.Limit))
	case core.WaitCapOrg:
		return nil, svcerr.ResourceExhausted(fmt.Sprintf(
			"this organization already has %d open waits, the most it may have; cancel a wait it no longer needs (cancel_wait) and try again", adm.Limit))
	}
	if !adm.Created {
		return resultOf(adm.Wait, false)
	}
	return &CreateResult{Wait: adm.Wait, Created: true, Mode: p.mode, Conditions: p.leaves, States: res.States, Deadline: p.deadline}, nil
}

// errArchivedChat refuses a wait in a chat its user has put away.
func errArchivedChat() error {
	return svcerr.FailedPrecondition("this chat is archived; an archived chat cannot wait")
}

// mainThread refuses a thread that is not the chat's main agent: a
// sub-agent that ended its turn would finish, and its wait would resume
// nothing.
func (s *service) mainThread(ctx context.Context, chatID, threadID string) error {
	th, err := s.deps.Threads.GetThread(ctx, threadID)
	if err != nil || th == nil {
		return svcerr.NotFound("thread")
	}
	if th.ChatID != chatID {
		return svcerr.InvalidArgument("waits: the thread is not in this chat")
	}
	switch {
	case th.Origin == core.ThreadOriginMain:
		return nil
	case th.Origin == "" && th.ParentThreadID == nil:
		// A thread from before origins were recorded: the root.
		return nil
	}
	return svcerr.FailedPrecondition("only the chat's main agent can wait: report back to your parent and let it call wait_for")
}

// resolveRepositories resolves each repository the leaves name, once, as
// owner, and records its id and GitHub's spelling of its name on them.
func (s *service) resolveRepositories(ctx context.Context, owner string, leaves []*reliantv1.WaitCondition) error {
	for _, name := range repositories(leaves) {
		repo, err := s.deps.GitHub.GetRepo(ctx, owner, name)
		switch {
		case errors.Is(err, conditions.ErrNoAccess):
			return svcerr.PermissionDenied(fmt.Sprintf(
				"no read access to %s with the chat owner's GitHub account (it does not exist, or they cannot see it)", name))
		case errors.Is(err, conditions.ErrNeedsReconnect):
			return svcerr.FailedPrecondition(
				"the chat owner's GitHub account is not connected to Reliant, or needs reconnecting; a wait on GitHub cannot be checked until they reconnect it")
		case err != nil:
			return svcerr.WithCause(svcerr.Unavailable(fmt.Sprintf("could not read %s on GitHub; try again shortly", name)), err)
		}
		for _, l := range leaves {
			if strings.EqualFold(leafRepository(l), name) {
				setRepository(l, repo)
			}
		}
	}
	return nil
}

// refusal is the error a first evaluation's failure refuses registration
// with: a read no retry fixes, or a GitHub connection to repair. A
// transient failure (a rate limit, GitHub unavailable, the budget run out)
// refuses nothing: the wait is stored and checked again.
func refusal(err error, leaves []*reliantv1.WaitCondition, i int) error {
	if err == nil {
		return nil
	}
	what := "a condition"
	if i >= 0 && i < len(leaves) {
		what = fmt.Sprintf("conditions[%d] (%s)", i, describe(leaves[i]))
	}
	switch {
	case errors.Is(err, conditions.ErrNoAccess):
		return svcerr.InvalidArgument(what + ": not found on GitHub, or not readable with the chat owner's GitHub account")
	case errors.Is(err, conditions.ErrNeedsReconnect):
		return svcerr.FailedPrecondition(
			"the chat owner's GitHub account is not connected to Reliant, or needs reconnecting; a wait on GitHub cannot be checked until they reconnect it")
	case conditions.IsHard(err):
		return svcerr.InvalidArgument(what + ": " + err.Error())
	}
	return nil
}

// resultOf is a stored wait as a CreateResult.
func resultOf(w *core.Wait, created bool) (*CreateResult, error) {
	leaves, err := conditions.UnmarshalConditions(w.Conditions)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to read the wait's conditions"), err)
	}
	states, err := conditions.UnmarshalStates(w.LeafState, len(leaves))
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to read the wait's conditions"), err)
	}
	return &CreateResult{Wait: w, Created: created, Mode: w.Mode, Conditions: leaves, States: states, Deadline: w.Deadline}, nil
}

// CancelInput is one cancel of a wait.
type CancelInput struct {
	WaitID string
	// ChatID, when set, is the chat the wait must belong to: an agent
	// cancels only its own chat's waits.
	ChatID string
	// By is who cancels: "agent" or "user".
	By string
	// Reason is kept on the wait; cut to MaxCancelReason bytes.
	Reason string
}

// Cancel cancels an open wait. Nothing is delivered into the chat: whoever
// cancelled it already knows. NotFound for no such wait (or one of another
// chat than ChatID); FailedPrecondition for one no longer open.
func (s *service) Cancel(ctx context.Context, in CancelInput) (*core.Wait, error) {
	w, err := s.Get(ctx, in.WaitID)
	if err != nil {
		return nil, err
	}
	if in.ChatID != "" && w.ChatID != in.ChatID {
		return nil, svcerr.NotFound("wait")
	}
	by := strings.TrimSpace(in.By)
	if by == "" {
		return nil, svcerr.InvalidArgument("waits: who cancels is required")
	}
	cancelled, err := s.deps.Store.CancelWait(ctx, w.ID, by, truncate(strings.TrimSpace(in.Reason), MaxCancelReason))
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to cancel the wait"), err)
	}
	if cancelled == nil {
		return nil, svcerr.FailedPrecondition(fmt.Sprintf("wait %s is no longer open", w.ID))
	}
	return cancelled, nil
}

// List lists waits newest first (core.WaitListFilter: one chat's, or one
// person's across their chats). It checks no access: the caller has.
func (s *service) List(ctx context.Context, f core.WaitListFilter) ([]*core.Wait, error) {
	if f.ChatID == "" && f.UserID == "" {
		return nil, svcerr.InvalidArgument("waits: a chat or a user is required")
	}
	out, err := s.deps.Store.ListWaits(ctx, f)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to list waits"), err)
	}
	return out, nil
}

// Get returns one wait; NotFound when there is none. It checks no access:
// the caller has.
func (s *service) Get(ctx context.Context, id string) (*core.Wait, error) {
	if id == "" {
		return nil, svcerr.InvalidArgument("waits: wait id is required")
	}
	w, err := s.deps.Store.GetWait(ctx, id)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to read the wait"), err)
	}
	if w == nil {
		return nil, svcerr.NotFound("wait")
	}
	return w, nil
}

func (s *service) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now()
	}
	return time.Now()
}

func (s *service) newID() string {
	if s.deps.NewID != nil {
		return s.deps.NewID()
	}
	return "w_" + uuid.NewString()
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// truncate cuts s to at most n bytes, on a rune boundary.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
