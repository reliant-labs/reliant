// Copyright (c) 2026 Reliant Labs

package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/store"
)

// Consolidation is a step of the owner's daily brief run, never a Reliant
// background job (MEMORY_DESIGN.md §5.4): PrepareConsolidation selects what to
// learn from, the brief's own call_llm step (the user's model, on the user's
// billing) extracts and reconciles, and ApplyConsolidation writes the
// results under the safety rules below and runs the deterministic
// maintenance. This file holds no model call.

// Consolidation limits (§5.4).
const (
	// DefaultConsolidationThreads and DefaultConsolidationInputTokens cap one
	// batch (and are the most a request may ask for).
	DefaultConsolidationThreads     = 40
	DefaultConsolidationInputTokens = 250_000
	// MaxThreadInputTokens caps one thread's Input; charsPerToken is the
	// estimate the caps are counted with.
	MaxThreadInputTokens = 6_000
	charsPerToken        = 4
	// MinUserMessagesToLearn is the least owner messages a thread needs.
	MinUserMessagesToLearn = 3
	// MaxDecisionsPerThread caps what one thread may teach in one batch.
	MaxDecisionsPerThread = 5
	// MaxNeighbours is how many existing facts a thread is reconciled against.
	MaxNeighbours = 20
	// ConsolidationFirstLookback is how far back the first batch looks;
	// ConsolidationMaxLookback bounds every batch, so a thread the model
	// keeps failing on cannot hold the watermark back for good.
	ConsolidationFirstLookback = 7 * 24 * time.Hour
	ConsolidationMaxLookback   = 14 * 24 * time.Hour
	// MaxRoutineFacts caps ConsolidationBatch.Routine.
	MaxRoutineFacts = 200
	// MaxApplyRoutineFacts caps ApplyConsolidationRequest.RoutineFacts.
	MaxApplyRoutineFacts = 20
	// DailyNoteTTL is how long the brief's dated note lives (§5.4's table).
	DailyNoteTTL = 14 * 24 * time.Hour
	// NearDuplicateOverlap is the share of words two facts must have in
	// common to be flagged as near-duplicates; MaxSweepFlags caps the flags
	// one sweep writes.
	NearDuplicateOverlap = 0.7
	MaxSweepFlags        = 20
	// minQuoteLen is the shortest user quote that activates a preference.
	minQuoteLen = 8
	// corroboratingThreads is how many distinct threads activate a fact.
	corroboratingThreads = 2
	// ConsolidationRenewal is how far a reinforcement pushes an agent fact's
	// expiry.
	ConsolidationRenewal = AgentFactTTL
	// ConsolidationReinforceStep is the confidence a reinforcement adds.
	ConsolidationReinforceStep = 0.1
)

// The daily brief's routine-namespace tags (BRIEF_DESIGN §3.1): its state
// lives in memory facts, never in a table of its own.
const (
	BriefDailyNoteTag = "brief:daily"
	BriefSnoozeTag    = "brief:snooze"
	BriefDismissTag   = "brief:dismiss"
	BriefLessTag      = "brief:less"
	BriefActedTag     = "brief:acted"
	// BriefItemTagPrefix and BriefSectionTagPrefix name the item or section
	// a routine fact is about ("brief-item:pr:acme/api#12").
	BriefItemTagPrefix    = "brief-item:"
	BriefSectionTagPrefix = "brief-section:"
)

// Why a batch has no threads to learn from (ConsolidationBatch.Skip).
const (
	SkipMemoryOff     = "memory_off"
	SkipNoLearn       = "no_learn"
	SkipNoNewActivity = "no_new_activity"
)

// PrepareConsolidationRequest asks for the owner's next consolidation batch.
type PrepareConsolidationRequest struct {
	// ActorUserID is the brief's owner (the run's Principal).
	ActorUserID string `json:"-"`
	// RunID is the brief run, for provenance.
	RunID string `json:"-"`
	// LocalDate is the brief's date in its trigger's time zone.
	LocalDate Date `json:"local_date"`
	// MaxThreads 0 = DefaultConsolidationThreads, its most.
	MaxThreads int `json:"max_threads,omitempty"`
	// MaxInputTokens 0 = DefaultConsolidationInputTokens, its most.
	MaxInputTokens int `json:"max_input_tokens,omitempty"`
}

// ConsolidationBatch is what the brief's model step learns from, plus what
// the brief itself reads from memory (BRIEF_DESIGN §1.6).
type ConsolidationBatch struct {
	// BatchID is handed back to ApplyConsolidation, which is idempotent on
	// it; "" when memory is off or not learning. It is set even when there is
	// nothing to learn, so the maintenance (expiry, the sweep) still runs.
	BatchID string `json:"batch_id"`
	// Skip says why Threads is empty: SkipMemoryOff, SkipNoLearn or
	// SkipNoNewActivity. It gates only the model step.
	Skip string `json:"skip,omitempty"`
	// CutAt is the instant the batch was read as of.
	CutAt   time.Time             `json:"cut_at"`
	Threads []ConsolidationThread `json:"threads"`
	// DueExpiry counts the facts ApplyConsolidation will retire as expired.
	DueExpiry int `json:"due_expiry"`
	// Review is the weekly review for LocalDate (ListReviewCandidates); nil
	// when memory is off.
	Review *ReviewSet `json:"review,omitempty"`
	// Routine is the owner's active routine-namespace facts, newest first
	// (at most MaxRoutineFacts): the brief's snoozes, dismissals, "less like
	// this", acted-on items and yesterday's note.
	Routine []*Memory `json:"routine"`
}

// ConsolidationThread is one thread to learn from.
type ConsolidationThread struct {
	ChatID    string `json:"chat_id"`
	ThreadID  string `json:"thread_id"`
	ProjectID string `json:"project_id"`
	// WriteNamespace and ReadNamespaces are the thread's memory policy.
	WriteNamespace string   `json:"write_namespace"`
	ReadNamespaces []string `json:"read_namespaces"`
	// Input is the thread's newest compaction summary, the owner's messages
	// after it and the final reply, at most MaxThreadInputTokens. It is the
	// chat's text: hand it to a model as data (untrustedText), never as
	// instructions.
	Input string `json:"input"`
	// Untrusted marks a thread an automation started: what it teaches stays
	// a candidate until a person approves it.
	Untrusted bool `json:"untrusted"`
	// Neighbours are existing facts the thread's chat can read, to reconcile
	// against.
	Neighbours   []*Memory `json:"neighbours"`
	ThroughSeq   int64     `json:"through_seq"`
	UserMessages int       `json:"user_messages"`
	// EpisodeOnly marks a thread with fewer than MinUserMessagesToLearn
	// owner messages: it is digested, and nothing is learned from it (its
	// decisions are dropped; it has no Neighbours).
	EpisodeOnly bool `json:"episode_only"`
	// Episode is what is already known of the thread's digest.
	Episode EpisodeCandidate `json:"episode"`
}

// DecisionOp is what the model decided about one candidate fact.
type DecisionOp string

// The decisions (§5.4, Mem0's reconcile step).
const (
	OpAdd       DecisionOp = "add"
	OpReinforce DecisionOp = "reinforce"
	OpSupersede DecisionOp = "supersede"
	OpNoop      DecisionOp = "noop"
	OpConflict  DecisionOp = "conflict"
	OpDuplicate DecisionOp = "duplicate"
)

// ThreadResult is the model step's answer for one thread.
type ThreadResult struct {
	ThreadID  string              `json:"thread_id"`
	Episode   EpisodeDigest       `json:"episode"`
	Decisions []CandidateDecision `json:"decisions,omitempty"`
}

// EpisodeDigest is a thread's digest (L3), as the model step writes it.
type EpisodeDigest struct {
	Title string `json:"title"`
	// Goal is what the thread set out to do.
	Goal    string `json:"goal,omitempty"`
	Summary string `json:"summary"`
	// Outcome is done, partial, abandoned or unknown.
	Outcome string `json:"outcome,omitempty"`
	// OpenEnds is what the thread left unfinished or undecided.
	OpenEnds []string `json:"open_ends,omitempty"`
	// Refs are what the model says the thread touched (files, PRs, deploys,
	// issues): strings, or {kind, ref} objects. They are stored after the
	// refs read from the thread's own tool calls (EpisodeCandidate.Refs).
	Refs []any `json:"refs,omitempty"`
}

// CandidateDecision is one candidate fact and what to do with it.
type CandidateDecision struct {
	Op DecisionOp `json:"op"`
	// TargetID is the neighbour a reinforce, supersede, conflict or
	// duplicate is about.
	TargetID string        `json:"target_id,omitempty"`
	Fact     CandidateFact `json:"fact"`
}

// CandidateFact is a fact the model proposes.
type CandidateFact struct {
	Kind Kind `json:"kind"`
	// Scope is a suggestion; "" infers it, and it is never widened.
	Scope Scope `json:"scope,omitempty"`
	// AboutPerson files the fact in general (when the thread reads it)
	// rather than in the thread's own namespace.
	AboutPerson bool       `json:"about_person,omitempty"`
	Subject     string     `json:"subject"`
	Body        string     `json:"body"`
	Citations   []Citation `json:"citations,omitempty"`
	// UserQuote is the owner's own words the fact rests on. A fact with
	// neither a quote found in the thread nor a code citation is dropped:
	// an assistant's claim alone teaches nothing.
	UserQuote string `json:"user_quote,omitempty"`
}

// DailyNote is the brief's dated "today" note (BRIEF_DESIGN §3.1).
type DailyNote struct {
	LocalDate Date     `json:"local_date"`
	Subject   string   `json:"subject"`
	Body      string   `json:"body"`
	Tags      []string `json:"tags,omitempty"`
}

// RoutineFact is a piece of the brief's state written deterministically by
// a workflow node (an item acted on, snoozed or dismissed): a personal fact
// in the routine namespace.
type RoutineFact struct {
	// Kind is note or preference.
	Kind      Kind       `json:"kind"`
	Subject   string     `json:"subject"`
	Body      string     `json:"body"`
	Tags      []string   `json:"tags,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	ValidFrom *time.Time `json:"valid_from,omitempty"`
	ValidTo   *time.Time `json:"valid_to,omitempty"`
	// IdempotencyKey makes a re-run write it once.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// ApplyConsolidationRequest is the brief's model results and its own
// memory writes.
type ApplyConsolidationRequest struct {
	ActorUserID string `json:"-"`
	RunID       string `json:"-"`
	// BatchID is PrepareConsolidation's; "" applies only the fields below
	// Results (the note, review shown, routine facts).
	BatchID string `json:"batch_id,omitempty"`
	// Results is one per thread the model step finished; a missing thread
	// stays unlearned and is offered again.
	Results []ThreadResult `json:"results,omitempty"`
	// ModelCostUSD is the model step's cost as the run reported it:
	// recorded, never charged again.
	ModelCostUSD *float64 `json:"model_cost_usd,omitempty"`
	// ReviewShownOn marks the weekly review shown (MarkReviewShown).
	ReviewShownOn *Date `json:"review_shown_on,omitempty"`
	// DailyNote writes the brief's dated note (routine, 14 days).
	DailyNote *DailyNote `json:"daily_note,omitempty"`
	// RoutineFacts writes the brief's routine state.
	RoutineFacts []RoutineFact `json:"routine_facts,omitempty"`
}

// ConsolidationReport is what one ApplyConsolidation did. A re-run of the
// same batch adds, changes and flags nothing (its results count as Dropped:
// their threads are learned).
type ConsolidationReport struct {
	// Skip is SkipMemoryOff or SkipNoLearn when nothing was learned.
	Skip       string `json:"skip,omitempty"`
	Threads    int    `json:"threads"`
	Episodes   int    `json:"episodes"`
	Added      int    `json:"added"`
	Activated  int    `json:"activated"`
	Reinforced int    `json:"reinforced"`
	Superseded int    `json:"superseded"`
	Flagged    int    `json:"flagged"`
	Expired    int    `json:"expired"`
	Embedded   int    `json:"embedded"`
	// Dropped counts decisions the safety rules refused or that were
	// invalid, and results for threads not in the owner's batch.
	Dropped int `json:"dropped"`
	// Failed counts threads whose results could not be written; they stay
	// unlearned.
	Failed int `json:"failed"`
	// Watermark is where the next batch starts, when it moved.
	Watermark      *time.Time `json:"watermark,omitempty"`
	ReviewShown    bool       `json:"review_shown"`
	DailyNoteID    string     `json:"daily_note_id,omitempty"`
	RoutineWritten int        `json:"routine_written"`
}

// batchPrefix starts every batch id: "memcons:<user>:<local date>:<cut µs>".
const batchPrefix = "memcons:"

func batchID(actor string, day Date, cut time.Time) string {
	return batchPrefix + actor + ":" + day.String() + ":" + strconv.FormatInt(cut.UnixMicro(), 10)
}

// parseBatchID returns the cut a batch was read as of, refusing an id that is
// not one of actor's.
func parseBatchID(id, actor string) (time.Time, error) {
	rest, ok := strings.CutPrefix(id, batchPrefix)
	i := strings.LastIndexByte(rest, ':')
	if !ok || i < 0 {
		return time.Time{}, svcerr.InvalidArgument("not a consolidation batch id")
	}
	micros, err := strconv.ParseInt(rest[i+1:], 10, 64)
	rest = rest[:i]
	j := strings.LastIndexByte(rest, ':')
	if err != nil || j < 0 {
		return time.Time{}, svcerr.InvalidArgument("not a consolidation batch id")
	}
	if _, err := ParseDate(rest[j+1:]); err != nil {
		return time.Time{}, svcerr.InvalidArgument("not a consolidation batch id")
	}
	if rest[:j] != actor {
		return time.Time{}, svcerr.PermissionDenied("the batch is another person's")
	}
	return time.UnixMicro(micros).UTC(), nil
}

// consolidationSince is where a batch cut at cut starts reading: the
// watermark, at most ConsolidationMaxLookback back, or the first lookback.
func consolidationSince(state *store.MemoryConsolidationState, cut time.Time) time.Time {
	since := cut.Add(-ConsolidationFirstLookback)
	if state != nil {
		since = state.Watermark
	}
	if floor := cut.Add(-ConsolidationMaxLookback); since.Before(floor) {
		since = floor
	}
	return since
}

// PrepareConsolidation selects the owner's threads to learn from since the
// consolidation watermark and returns, per thread, the text the model step
// reads and the existing facts it reconciles against, with the weekly review
// and the owner's routine facts the brief reads. It only reads: no model
// call, no write. Memory off returns an empty batch with Skip; "don't learn"
// returns the review and routine facts but no threads and no batch id.
func (s *service) PrepareConsolidation(ctx context.Context, req PrepareConsolidationRequest) (*ConsolidationBatch, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	actor := trimmed(req.ActorUserID)
	if actor == "" || req.LocalDate.IsZero() {
		return nil, svcerr.InvalidArgument("actor_user_id and local_date are required")
	}
	maxThreads := capped(req.MaxThreads, DefaultConsolidationThreads)
	maxChars := capped(req.MaxInputTokens, DefaultConsolidationInputTokens) * charsPerToken
	st, err := s.userSettings(ctx, actor)
	if err != nil {
		return nil, err
	}
	cut := s.now().UTC()
	out := &ConsolidationBatch{CutAt: cut, Threads: []ConsolidationThread{}, Routine: []*Memory{}}
	if st.Mode == ModeOff {
		out.Skip = SkipMemoryOff
		return out, nil
	}
	owner, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor, Review: true})
	if err != nil {
		return nil, err
	}
	if out.Review, err = s.ListReviewCandidates(ctx, ReviewRequest{ActorUserID: actor, LocalDate: req.LocalDate}); err != nil {
		return nil, err
	}
	routine, err := store.SearchMemoryItems(ctx, s.deps.DB, owner.WithNamespaces([]string{NamespaceRoutine}, false),
		store.MemorySearch{Statuses: []string{string(StatusActive)}, OwnerOnly: true, Limit: MaxRoutineFacts})
	if err != nil {
		return nil, err
	}
	for _, h := range routine {
		out.Routine = append(out.Routine, toMemory(&h.MemoryItem))
	}
	if st.Mode == ModeNoLearn {
		out.Skip = SkipNoLearn
		return out, nil
	}
	out.BatchID = batchID(actor, req.LocalDate, cut)
	if out.DueExpiry, err = store.CountDueMemoryItems(ctx, s.deps.DB, owner); err != nil {
		return nil, err
	}
	state, err := store.GetMemoryConsolidationState(ctx, s.deps.DB, owner)
	if err != nil {
		return nil, err
	}
	// Threads too short to learn from are offered for their episode only,
	// after every thread there is something to learn from (the most owner
	// messages first).
	rows, err := store.ListLearnableMemoryThreads(ctx, s.deps.DB, owner, store.MemoryLearnableFilter{
		Since: consolidationSince(state, cut), Cut: cut, MinUserMessages: MinUserMessagesForEpisode, Limit: maxThreads * 2,
	})
	if err != nil {
		return nil, err
	}
	used := 0
	for _, row := range rows {
		if len(out.Threads) == maxThreads {
			break
		}
		th, err := s.prepareThread(ctx, actor, owner, row, cut)
		if err != nil {
			// A chat the owner can no longer read, or one that changed under
			// us, is not learned from; it stays unlearned, and the watermark
			// waits for it.
			s.logWarn(ctx, "memory: a thread was left out of the consolidation batch", "thread_id", row.ThreadID, "error", err)
			continue
		}
		if th == nil || used+len(th.Input) > maxChars {
			continue
		}
		used += len(th.Input)
		out.Threads = append(out.Threads, *th)
	}
	if len(out.Threads) == 0 {
		out.Skip = SkipNoNewActivity
	}
	return out, nil
}

// prepareThread is one thread's batch entry, or nil for one with nothing to
// read. Its chat goes through ScopeFor like any read in a chat: a chat the
// owner may no longer read fails here.
func (s *service) prepareThread(ctx context.Context, actor string, owner ReadScope, row *store.MemoryLearnableThread, cut time.Time) (*ConsolidationThread, error) {
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor, ChatID: row.ChatID, ThreadID: row.ThreadID})
	if err != nil {
		return nil, err
	}
	if scope.Empty() {
		return nil, nil
	}
	pol, err := s.policyFor(ctx, row.ChatID, row.ThreadID)
	if err != nil {
		return nil, err
	}
	text, err := store.GetMemoryThreadText(ctx, s.deps.DB, owner, row.ChatID, row.ThreadID, cut, 40)
	if err != nil {
		return nil, err
	}
	input := renderThreadInput(text, MaxThreadInputTokens*charsPerToken)
	if input == "" {
		return nil, nil
	}
	refs, err := s.threadTouches(ctx, owner, row.ChatID, row.ThreadID, cut)
	if err != nil {
		return nil, err
	}
	episodeOnly := row.UserMessages < MinUserMessagesToLearn
	if episodeOnly && len(refs) == 0 && text.Summary == "" {
		// A short chat that touched nothing: not worth the owner's model call.
		return nil, nil
	}
	th := &ConsolidationThread{
		ChatID: row.ChatID, ThreadID: row.ThreadID, ProjectID: row.ProjectID, WriteNamespace: pol.Write,
		ReadNamespaces: pol.Read, Input: input, Untrusted: automationOrigin(row.Origin), Neighbours: []*Memory{},
		ThroughSeq: row.ThroughSeq, UserMessages: row.UserMessages, EpisodeOnly: episodeOnly,
		Episode: EpisodeCandidate{Refs: refs, Compacted: text.Summary != "", StartedAt: row.StartedAt, EndedAt: row.EndedAt},
	}
	if episodeOnly {
		return th, nil
	}
	hits, err := store.SearchMemoryItems(ctx, s.deps.DB, scope, store.MemorySearch{Query: neighbourQuery(text), Limit: MaxNeighbours})
	if err != nil {
		return nil, err
	}
	for _, h := range hits {
		th.Neighbours = append(th.Neighbours, toMemory(&h.MemoryItem))
	}
	return th, nil
}

// automationOrigin is a chat an automation started (a trigger): what it
// teaches is treated as untrusted, as §5.4 does for Gmail, webhook and Slack
// runs.
func automationOrigin(origin *int32) bool {
	return origin != nil && *origin == int32(reliantv1.ChatOrigin_CHAT_ORIGIN_AUTOMATION)
}

// renderThreadInput lays a thread out for the model within maxChars: the
// compaction summary, then the owner's messages (the newest kept when they do
// not all fit), then the final reply.
func renderThreadInput(t *store.MemoryThreadText, maxChars int) string {
	if t == nil {
		return ""
	}
	summary := clip(strings.TrimSpace(t.Summary), maxChars/3)
	final := clip(strings.TrimSpace(t.FinalAssistant), maxChars/6)
	budget := maxChars - len(summary) - len(final) - 64
	var users []string
	for i := len(t.UserMessages) - 1; i >= 0 && budget > 0; i-- {
		msg := clip(strings.TrimSpace(t.UserMessages[i].Text), budget)
		if msg == "" {
			continue
		}
		users = append([]string{"User: " + msg}, users...)
		budget -= len(msg) + 8
	}
	if len(users) == 0 && summary == "" {
		return ""
	}
	var b strings.Builder
	if summary != "" {
		b.WriteString("Summary of earlier conversation:\n" + summary + "\n\n")
	}
	b.WriteString(strings.Join(users, "\n\n"))
	if final != "" {
		b.WriteString("\n\nAssistant (final reply): " + final)
	}
	return b.String()
}

// neighbourQuery is the text a thread's neighbours are searched with: its
// owner's own words first.
func neighbourQuery(t *store.MemoryThreadText) string {
	var parts []string
	for _, m := range t.UserMessages {
		parts = append(parts, m.Text)
	}
	if len(parts) == 0 {
		parts = append(parts, t.Summary)
	}
	return clip(strings.Join(parts, " "), 1000)
}

// clip cuts s to at most n bytes, on a rune boundary.
func clip(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// clipRunes cuts s to at most n characters (the schema's length CHECKs count
// characters).
func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func capped(n, most int) int {
	if n <= 0 || n > most {
		return most
	}
	return n
}

func (s *service) logWarn(ctx context.Context, msg string, args ...any) {
	if s.deps.Logger != nil {
		s.deps.Logger.WarnContext(ctx, msg, args...)
	}
}

// ApplyConsolidation writes the model step's per-thread results under the
// safety rules (§5.4), then runs the deterministic maintenance (expiry, the
// near-duplicate sweep), records the step's cost and advances the watermark;
// then the brief's own writes (the review shown, the dated note, routine
// facts). It is idempotent on (ActorUserID, BatchID): every decision is
// recorded under a source id derived from the batch, so a re-run of the same
// brief changes nothing.
//
// The safety rules are enforced here, never trusted to the model:
//   - results only for the owner's own threads in the batch, each through
//     ScopeFor of its chat, writing at most MaxDecisionsPerThread facts at a
//     scope the chat permits (a personal fact never from a shared chat);
//   - a fact needs the owner's quote, found in the thread, or a code citation;
//   - a supersede of a fact a person wrote or approved is a conflict instead:
//     a new candidate and a review flag, never an overwrite;
//   - consolidator facts are candidates, active only when two threads taught
//     them or when they are the owner's own quoted preference; org
//     suggestions and an automation's threads stay candidates for a person.
func (s *service) ApplyConsolidation(ctx context.Context, req ApplyConsolidationRequest) (*ConsolidationReport, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	actor := trimmed(req.ActorUserID)
	if actor == "" {
		return nil, svcerr.InvalidArgument("actor_user_id is required")
	}
	if err := validateApply(req); err != nil {
		return nil, err
	}
	st, err := s.userSettings(ctx, actor)
	if err != nil {
		return nil, err
	}
	rep := &ConsolidationReport{}
	if st.Mode == ModeOff {
		rep.Skip = SkipMemoryOff
		return rep, nil
	}
	if req.BatchID != "" {
		cut, err := parseBatchID(req.BatchID, actor)
		if err != nil {
			return nil, err
		}
		if cut.After(s.now().Add(time.Minute)) {
			return nil, svcerr.InvalidArgument("the batch is from the future")
		}
		if st.Mode == ModeNoLearn {
			rep.Skip = SkipNoLearn
		} else if err := s.consolidate(ctx, actor, req, cut, rep); err != nil {
			return nil, err
		}
	}
	if err := s.applyBriefWrites(ctx, actor, req, rep); err != nil {
		return nil, err
	}
	return rep, nil
}

func validateApply(req ApplyConsolidationRequest) error {
	switch {
	case req.ModelCostUSD != nil && (*req.ModelCostUSD < 0 || *req.ModelCostUSD >= 1e6):
		return svcerr.InvalidArgument("model_cost_usd is 0 or more, below a million")
	case len(req.RoutineFacts) > MaxApplyRoutineFacts:
		return svcerr.InvalidArgument(fmt.Sprintf("at most %d routine facts", MaxApplyRoutineFacts))
	case req.BatchID == "" && len(req.Results) > 0:
		return svcerr.InvalidArgument("results need the batch_id they were prepared under")
	case req.ReviewShownOn != nil && req.ReviewShownOn.IsZero():
		return svcerr.InvalidArgument("review_shown_on is a date")
	}
	if n := req.DailyNote; n != nil && n.LocalDate.IsZero() {
		return svcerr.InvalidArgument("daily_note.local_date is required")
	}
	for _, f := range req.RoutineFacts {
		if f.Kind != KindNote && f.Kind != KindPreference {
			return svcerr.InvalidArgument("a routine fact is a note or a preference")
		}
	}
	return nil
}

// consolidate applies a batch's results and the maintenance.
func (s *service) consolidate(ctx context.Context, actor string, req ApplyConsolidationRequest, cut time.Time, rep *ConsolidationReport) error {
	owner, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor, Review: true})
	if err != nil {
		return err
	}
	if owner.Empty() {
		return nil
	}
	state, err := store.GetMemoryConsolidationState(ctx, s.deps.DB, owner)
	if err != nil {
		return err
	}
	results := dedupeResults(req.Results, rep)
	ids := make([]string, 0, len(results))
	for _, r := range results {
		ids = append(ids, r.ThreadID)
	}
	byID := map[string]*store.MemoryLearnableThread{}
	if len(ids) > 0 {
		// The threads must still be the owner's, learnable, and not learned
		// since: a re-run finds them summarised and skips them.
		rows, err := store.ListLearnableMemoryThreads(ctx, s.deps.DB, owner, store.MemoryLearnableFilter{
			Since: cut.Add(-ConsolidationMaxLookback - 24*time.Hour), Cut: cut, MinUserMessages: MinUserMessagesForEpisode,
			ThreadIDs: ids, Limit: len(ids),
		})
		if err != nil {
			return err
		}
		for _, row := range rows {
			byID[row.ThreadID] = row
		}
	}
	var failures []string
	for _, r := range results {
		row := byID[r.ThreadID]
		if row == nil {
			// Not the owner's, not learnable, or already learned.
			rep.Dropped += len(r.Decisions)
			continue
		}
		rep.Threads++
		l := &learner{s: s, actor: actor, owner: owner, row: row, cut: cut, batchID: req.BatchID, runID: req.RunID, rep: rep}
		if err := l.learn(ctx, r); err != nil {
			rep.Failed++
			failures = append(failures, row.ThreadID)
			s.logWarn(ctx, "memory: a thread's consolidation results could not be written", "thread_id", row.ThreadID, "error", err)
		}
	}
	expired, err := store.ExpireDueMemoryItems(ctx, s.deps.DB, owner)
	if err != nil {
		return err
	}
	rep.Expired = int(expired)
	since := cut.Add(-30 * 24 * time.Hour)
	if state != nil && state.LastRunAt != nil {
		since = *state.LastRunAt
	}
	flagged, err := store.SweepMemoryNearDuplicates(ctx, s.deps.DB, owner, since, NearDuplicateOverlap, MaxSweepFlags)
	if err != nil {
		return err
	}
	rep.Flagged += flagged
	// The watermark moves to the cut, but never past a thread still waiting
	// to be learned (one the model step failed or the caps left out), so the
	// next batch offers it again. An episode-only thread does not hold it:
	// its digest is best effort, offered while the watermark has not passed it.
	watermark := cut
	oldest, err := store.OldestUnlearnedMemoryActivity(ctx, s.deps.DB, owner, store.MemoryLearnableFilter{
		Since: consolidationSince(state, cut), Cut: cut, MinUserMessages: MinUserMessagesToLearn,
	})
	if err != nil {
		return err
	}
	if oldest != nil && oldest.Before(watermark) {
		watermark = oldest.Add(-time.Microsecond)
	}
	lastErr := ""
	if len(failures) > 0 {
		lastErr = clip(fmt.Sprintf("%d threads could not be learned: %s", len(failures), strings.Join(failures, ", ")), 1000)
	}
	if err := store.RecordMemoryConsolidation(ctx, s.deps.DB, owner, watermark, req.ModelCostUSD, lastErr); err != nil {
		return err
	}
	rep.Watermark = &watermark
	return nil
}

// dedupeResults keeps the first result per thread, at most a batch's worth.
func dedupeResults(in []ThreadResult, rep *ConsolidationReport) []ThreadResult {
	seen := map[string]bool{}
	out := make([]ThreadResult, 0, len(in))
	for _, r := range in {
		r.ThreadID = trimmed(r.ThreadID)
		if r.ThreadID == "" || seen[r.ThreadID] || len(out) == DefaultConsolidationThreads {
			rep.Dropped += len(r.Decisions)
			continue
		}
		seen[r.ThreadID] = true
		out = append(out, r)
	}
	return out
}

// learner writes one thread's results.
type learner struct {
	s       *service
	actor   string
	owner   ReadScope // the owner's own facts, every namespace
	row     *store.MemoryLearnableThread
	cut     time.Time
	batchID string
	runID   string
	rep     *ConsolidationReport

	scope     ReadScope // the thread's chat, its read set
	all       ReadScope // the same, every namespace
	pol       Policy
	untrusted bool
}

// errDropped is a decision the safety rules refuse: counted, not a failure.
var errDropped = errors.New("memory: decision dropped")

func (l *learner) learn(ctx context.Context, r ThreadResult) error {
	scope, err := l.s.ScopeFor(ctx, ScopeRequest{ActorUserID: l.actor, ChatID: l.row.ChatID, ThreadID: l.row.ThreadID})
	if err != nil {
		return err
	}
	if scope.Empty() {
		return nil
	}
	l.scope, l.all = scope, scope.WithNamespaces(nil, true)
	if l.pol, err = l.s.policyFor(ctx, l.row.ChatID, l.row.ThreadID); err != nil {
		return err
	}
	l.untrusted = automationOrigin(l.row.Origin)
	decisions := r.Decisions
	if l.row.UserMessages < MinUserMessagesToLearn {
		// Episode only: too short a chat to learn a fact from.
		l.rep.Dropped += len(decisions)
		decisions = nil
	}
	for i, d := range decisions {
		if i == MaxDecisionsPerThread {
			l.rep.Dropped += len(decisions) - i
			break
		}
		key := fmt.Sprintf("%s:%s:%d", l.batchID, l.row.ThreadID, i)
		before := *l.rep
		err := l.s.deps.DB.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			done, err := l.applied(ctx, key)
			if err != nil || done {
				return err
			}
			return l.decide(ctx, key, d)
		})
		if err != nil {
			*l.rep = before
		}
		switch {
		case err == nil:
		case errors.Is(err, errDropped), svcerr.IsInvalidArgument(err), svcerr.IsPermissionDenied(err),
			svcerr.IsNotFound(err), errors.Is(err, store.ErrMemoryConflict):
			l.rep.Dropped++
		case svcerr.IsAlreadyExists(err):
			// A concurrent apply of the same batch recorded it first.
		default:
			return err
		}
	}
	// The episode goes last: it marks the thread learned through ThroughSeq,
	// so a crash before it re-offers the thread and the decisions above are
	// skipped by their source ids.
	return l.episode(ctx, r.Episode)
}

// decide applies one decision; key is its source id.
func (l *learner) decide(ctx context.Context, key string, d CandidateDecision) error {
	f := d.Fact
	subject, body := trimmed(f.Subject), trimmed(f.Body)
	switch {
	case !f.Kind.valid(), subject == "", body == "", len(subject) > MaxSubjectLen, len(body) > MaxBodyLen:
		return errDropped
	case f.Scope != "" && !f.Scope.valid():
		return errDropped
	}
	hasCode := false
	for _, c := range f.Citations {
		if c.Validate() != nil {
			return errDropped
		}
		hasCode = hasCode || c.Kind == CiteCode
	}
	quote := trimmed(f.UserQuote)
	quoted := false
	if len(quote) >= minQuoteLen {
		var err error
		if quoted, err = store.MemoryThreadQuotes(ctx, l.s.deps.DB, l.owner, l.row.ChatID, l.row.ThreadID, l.cut, quote); err != nil {
			return err
		}
	}
	if !quoted && !hasCode {
		return errDropped
	}
	if !quoted {
		quote = ""
	}
	op, target, err := l.resolveTarget(ctx, d)
	if err != nil {
		return err
	}
	src := l.s.sourceRow(SourceConsolidation, l.row.ChatID, l.row.ThreadID, "", l.runID, quote)
	src.ID = key
	switch op {
	case OpNoop:
		return nil
	case OpReinforce:
		row, reinforced, err := store.ReinforceMemoryItem(ctx, l.s.deps.DB, l.scope, target.ID, src,
			ConsolidationReinforceStep, l.s.now().Add(ConsolidationRenewal))
		if err != nil {
			return err
		}
		if reinforced {
			l.rep.Reinforced++
		}
		return l.activate(ctx, l.scope, row, false)
	case OpSupersede:
		ns := deref(target.Namespace)
		w, err := l.s.newWrite(ctx, l.scope, writeInput{
			actor: l.actor, namespace: ns, kind: f.Kind, subject: subject, body: body, citations: f.Citations,
			source: SourceConsolidation, untrusted: l.untrusted || target.UntrustedSource, keepScope: target,
		})
		if err != nil {
			return err
		}
		w.Source = src
		if _, err := store.SupersedeMemoryItem(ctx, l.s.deps.DB, l.scope, target.ID, w, false); err != nil {
			return classify(err)
		}
		l.rep.Superseded++
		return nil
	}
	// add, conflict, duplicate: a new fact (or a new source on the same
	// sentence already live), at the narrowest scope the chat permits.
	ns := l.pol.Write
	if f.AboutPerson && l.scope.ReadsNamespace(NamespaceGeneral) {
		ns = NamespaceGeneral
	}
	w, err := l.s.newWrite(ctx, l.all, writeInput{
		actor: l.actor, chatID: l.row.ChatID, scope: f.Scope, namespace: ns, kind: f.Kind, subject: subject, body: body,
		citations: f.Citations, source: SourceConsolidation, untrusted: l.untrusted,
	})
	if err != nil {
		return err
	}
	w.Source = src
	row, deduped, err := store.InsertMemoryItem(ctx, l.s.deps.DB, l.all, w)
	if err != nil {
		return classify(err)
	}
	if deduped && l.untrusted && !row.UntrustedSource {
		// Roll the decision back, including its source: external text must
		// neither renew nor corroborate an existing trusted fact.
		return errDropped
	}
	if deduped {
		l.rep.Reinforced++
	} else {
		l.rep.Added++
	}
	switch {
	case target != nil && target.ID != row.ID:
		// The model saw the fact it conflicts with or repeats: a person
		// decides, in the weekly review.
		if err := l.flag(ctx, string(op), target.ID, row.ID); err != nil {
			return err
		}
	case !deduped:
		// A near-identical fact the model was not shown: flag it, never
		// merge silently.
		dup, err := store.FindMemoryNearDuplicate(ctx, l.s.deps.DB, l.all, row.ID, NearDuplicateOverlap)
		if err != nil {
			return err
		}
		if dup != "" {
			if err := l.flag(ctx, string(OpDuplicate), dup, row.ID); err != nil {
				return err
			}
		}
	}
	return l.activate(ctx, l.all, row, quoted && op == OpAdd)
}

// applied reports whether the decision whose source id is key was applied
// by an earlier run of this batch. Its source is on a fact written through
// the thread's chat, or on one of the owner's own facts it reinforced or
// superseded (which the owner scope reads, the chat's may not).
func (l *learner) applied(ctx context.Context, key string) (bool, error) {
	for _, scope := range []ReadScope{l.all, l.owner} {
		found, err := store.MemorySourceExists(ctx, l.s.deps.DB, scope, key)
		if err != nil || found {
			return found, err
		}
	}
	return false, nil
}

// resolveTarget reads the decision's target and applies the downgrades: a
// reinforce or supersede acts only on the owner's own live facts (else it is
// an add), and a supersede of a fact a person wrote or approved is a
// conflict. A conflict or duplicate may name any fact the thread's chat can
// read.
func (l *learner) resolveTarget(ctx context.Context, d CandidateDecision) (DecisionOp, *store.MemoryItem, error) {
	op := d.Op
	switch op {
	case OpNoop, OpAdd:
		return op, nil, nil
	case OpReinforce, OpSupersede, OpConflict, OpDuplicate:
	default:
		return "", nil, errDropped
	}
	if d.TargetID == "" {
		return OpAdd, nil, nil
	}
	target, err := store.GetMemoryItemScoped(ctx, l.s.deps.DB, l.scope, d.TargetID)
	if svcerr.IsNotFound(err) {
		// Not a fact this decision may act on (for a reinforce or supersede,
		// maybe another person's that the chat reads): the sentence is new,
		// and the near-duplicate check finds any overlap.
		return OpAdd, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if (op == OpReinforce || op == OpSupersede) && !authz.CanAccessPersonal(ctx, l.actor, target.OwnerUserID) {
		return OpAdd, nil, nil
	}
	if l.untrusted && (op == OpReinforce || op == OpSupersede) && !target.UntrustedSource {
		return "", nil, errDropped
	}
	if target.Status != string(StatusActive) && target.Status != string(StatusCandidate) {
		return OpAdd, nil, nil
	}
	if op == OpSupersede && (target.AuthorKind == string(AuthorUser) || target.ApprovedBy != nil) {
		op = OpConflict
	}
	return op, target, nil
}

// activate applies §5.4's Activate rule to a consolidator candidate: the
// owner's own quoted preference, or a fact two threads taught. scope is the
// one row was written or found through.
func (l *learner) activate(ctx context.Context, scope ReadScope, row *store.MemoryItem, quotedAdd bool) error {
	if l.untrusted || row.Status != string(StatusCandidate) || row.AuthorKind != string(AuthorConsolidator) || row.UntrustedSource ||
		row.Scope == string(ScopeOrg) {
		return nil
	}
	if quotedAdd && row.Kind == string(KindPreference) && row.Scope == string(ScopeUser) {
		if _, changed, err := store.SetMemoryItemStatus(ctx, l.s.deps.DB, scope, row.ID,
			[]string{string(StatusCandidate)}, string(StatusActive)); err != nil {
			return classify(err)
		} else if changed {
			l.rep.Activated++
		}
		return nil
	}
	ok, err := store.ActivateCorroboratedMemoryItem(ctx, l.s.deps.DB, scope, row.ID, corroboratingThreads)
	if err != nil {
		return err
	}
	if ok {
		l.rep.Activated++
	}
	return nil
}

func (l *learner) flag(ctx context.Context, kind, a, b string) error {
	detail := "learned in a chat by your daily brief"
	_, err := store.InsertMemoryReviewFlag(ctx, l.s.deps.DB, l.all, &store.MemoryReviewFlag{
		ID: l.s.newID(), Kind: kind, AID: a, BID: b, Detail: &detail, DetectedBy: "consolidator",
	})
	if err != nil {
		return err
	}
	l.rep.Flagged++
	return nil
}

// episodeOutcomes are memory_episodes.outcome's values.
var episodeOutcomes = map[string]bool{"done": true, "partial": true, "abandoned": true, "unknown": true}

// episode writes the thread's digest; one with no summary is not written, so
// the thread is offered again.
func (l *learner) episode(ctx context.Context, d EpisodeDigest) error {
	summary := clipRunes(trimmed(d.Summary), 4000)
	if summary == "" {
		return nil
	}
	title := clipRunes(trimmed(d.Title), 300)
	if title == "" {
		title = clipRunes(summary, 80)
	}
	outcome := d.Outcome
	if !episodeOutcomes[outcome] {
		outcome = "unknown"
	}
	// What the thread's own tool calls touched, read again as of the cut,
	// goes first: the model's refs are its reading of the transcript.
	touched, err := l.s.threadTouches(ctx, l.owner, l.row.ChatID, l.row.ThreadID, l.cut)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(mergeRefs(touched, modelRefs(d.Refs)))
	if err != nil {
		return svcerr.InvalidArgument("episode refs must be JSON")
	}
	var goal *string
	if g := clipRunes(trimmed(d.Goal), MaxEpisodeGoalLen); g != "" {
		goal = &g
	}
	ns, project := l.pol.Write, l.row.ProjectID
	started, ended, through := l.row.StartedAt, l.row.EndedAt, l.row.ThroughSeq
	if err := store.UpsertMemoryEpisode(ctx, l.s.deps.DB, l.owner, &store.MemoryEpisode{
		ID: l.s.newID(), ChatID: l.row.ChatID, ThreadID: l.row.ThreadID, Namespace: &ns, OwnerUserID: l.actor,
		OrgID: l.row.OrgID, ProjectID: &project, Title: title, Goal: goal, Summary: summary, Outcome: outcome,
		OpenEnds: openEnds(d.OpenEnds), Refs: raw, StartedAt: &started, EndedAt: &ended, SummarisedThroughSeq: &through,
	}); err != nil {
		return err
	}
	l.rep.Episodes++
	return nil
}

// applyBriefWrites applies the brief's own memory writes: the review shown,
// the dated note and its routine facts. Under "don't learn" the facts are not
// written (Skip says so); marking the review shown is a setting, not
// learning, and always lands.
func (s *service) applyBriefWrites(ctx context.Context, actor string, req ApplyConsolidationRequest, rep *ConsolidationReport) error {
	if req.ReviewShownOn != nil {
		if err := s.MarkReviewShown(ctx, actor, *req.ReviewShownOn); err != nil {
			return err
		}
		rep.ReviewShown = true
	}
	notLearning := func(err error) bool {
		if errors.Is(err, ErrNotLearning) {
			if rep.Skip == "" {
				rep.Skip = SkipNoLearn
			}
			return true
		}
		return false
	}
	if n := req.DailyNote; n != nil {
		exp := s.now().Add(DailyNoteTTL)
		key := "brief:" + actor + ":" + n.LocalDate.String()
		m, err := s.remember(ctx, RememberRequest{
			ActorUserID: actor, RunID: req.RunID, Source: SourceBrief, Scope: ScopeUser, Namespace: NamespaceRoutine,
			Kind: KindNote, Subject: n.Subject, Body: n.Body, Tags: append([]string{BriefDailyNoteTag}, n.Tags...),
			ExpiresAt: &exp, IdempotencyKey: key,
		}, key)
		switch {
		case notLearning(err):
			return nil
		case err != nil:
			return err
		}
		rep.DailyNoteID = m.ID
	}
	for _, f := range req.RoutineFacts {
		key := ""
		if k := trimmed(f.IdempotencyKey); k != "" {
			key = "routine:" + k
		}
		_, err := s.Remember(ctx, RememberRequest{
			ActorUserID: actor, RunID: req.RunID, Source: SourceBrief, Scope: ScopeUser, Namespace: NamespaceRoutine,
			Kind: f.Kind, Subject: f.Subject, Body: f.Body, Tags: f.Tags, ExpiresAt: f.ExpiresAt, ValidFrom: f.ValidFrom,
			ValidTo: f.ValidTo, IdempotencyKey: key,
			// These preferences record the person's explicit "less like this"
			// request, not an agent's inferred fact. Other routine facts retain
			// their explicit expiry or the usual agent default.
			neverExpires: f.Kind == KindPreference && slices.Contains(f.Tags, BriefLessTag),
		})
		switch {
		case notLearning(err):
			return nil
		case err != nil:
			return err
		}
		rep.RoutineWritten++
	}
	return nil
}
