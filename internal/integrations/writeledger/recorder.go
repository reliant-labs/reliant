// Copyright (c) 2025 Reliant Labs
package writeledger

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/observe"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/linearissue"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// settleTimeout bounds completing a row after the call returned. The caller's
// context may already be cancelled (the call timed out); the row still has to
// be settled, because an intent that stays "intent" forever looks pending.
const settleTimeout = 10 * time.Second

// Recorder is the Service: it builds the decorated runner.
type Recorder struct {
	store     Store
	runs      RunLookup
	workflows WorkflowLoader
	links     PRLinker
	now       func() time.Time
}

// New builds the write ledger.
func New(deps Deps) Service {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Recorder{store: deps.Store, runs: deps.Runs, workflows: deps.Workflows, links: deps.PRLinks, now: now}
}

// Wrap returns inner with every mutating call recorded.
// A nil Recorder wraps nothing: inner is returned as it is.
func (r *Recorder) Wrap(inner Runner) Runner {
	if r == nil {
		return inner
	}
	return &recorded{rec: r, inner: inner}
}

type recorded struct {
	rec   *Recorder
	inner Runner
}

// RunAuthenticated records the intent, makes the call, and settles the row.
//
// A mutating call whose intent cannot be recorded is NOT made: the origin of its
// echo could never be told apart from a stranger's, and an unattributable write
// is how two workflows loop forever. The refusal is a retryable error result,
// and nothing was sent, so retrying is safe.
//
// Neither is one an earlier attempt or start of the same step may have sent
// (cutoff.go): the error is then a *CutOffError or an *UnreadError.
func (d *recorded) RunAuthenticated(ctx context.Context, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any, src httpaction.CredentialSource, site httpaction.CallSite) (*httpaction.Result, error) {
	if !a.GetMutates() {
		return d.inner.RunAuthenticated(ctx, m, a, params, src, site)
	}
	if err := d.rec.earlierAttempt(ctx, m, a, params, site); err != nil {
		return nil, err
	}
	// Resolve workspace-local Linear identifiers before recording or sending a
	// write. The same identifier can name unrelated issues in two workspaces;
	// only the UUID is safe for an echo that beats the write's response.
	if m.GetId() == "linear" && (a.GetId() == "comment.create" || a.GetId() == "issue.update") {
		ref, _ := params["issue_id"].(string)
		if _, err := uuid.Parse(ref); err != nil || len(ref) != 36 {
			read, ok := manifest.Action(m, "issue.get")
			if !ok {
				return nil, errors.New("linear: cannot resolve issue identifier without issue.get; nothing was sent")
			}
			readParams := map[string]any{"issue_id": params["issue_id"]}
			if connection, ok := params["connection"]; ok {
				readParams["connection"] = connection
			}
			res, err := d.inner.RunAuthenticated(ctx, m, read, readParams, src, site)
			if err != nil || (res != nil && res.IsError) {
				return res, err
			}
			var id string
			if res != nil {
				id, _ = res.Data["id"].(string)
			}
			issueID, err := uuid.Parse(id)
			if err != nil {
				return nil, errors.New("linear: issue.get returned no issue UUID; nothing was sent")
			}
			resolved := make(map[string]any, len(params))
			for k, v := range params {
				resolved[k] = v
			}
			resolved["issue_id"] = issueID.String()
			params = resolved
		}
	}
	// Keep Linear's provider identity compatible with workers that only know
	// the scheduled execution, and remember it under the stable write identity.
	issueKey, err := d.rec.issueKey(ctx, m, a, site)
	if err != nil {
		return nil, err
	}
	// A Linear issue's id is chosen before it is created, so the intent row
	// names the issue its echo will be about. The id is the plan's only: the
	// executor derives the same one from the same key.
	planned := params
	if m.GetId() == "linear" && a.GetId() == "issue.create" {
		if site.ExecutionKey == "" {
			site.ExecutionKey = uuid.NewString()
		}
		planned = make(map[string]any, len(params)+1)
		for k, v := range params {
			planned[k] = v
		}
		if issueKey == "" {
			issueKey = site.ExecutionKey
		}
		planned["id"] = linearissue.ID(issueKey)
	}
	r := d.rec
	p := planFor(m.GetId(), a.GetId(), planned)
	actor := core.IntegrationActorOwner
	if site.ActingIdentity == httpaction.IdentityApp {
		actor = core.IntegrationActorApp
	}
	w := &core.IntegrationWrite{
		ID:          writeID(site, m.GetId(), a.GetId(), site.Attempt),
		NodeID:      site.NodeID,
		ToolCallID:  site.ToolCallID,
		Integration: m.GetId(),
		Action:      a.GetId(),
		Actor:       actor,
		Scope:       p.scope,
		Target:      p.target,
		Correlation: p.correlation.Map(),
		Status:      core.IntegrationWriteIntent,
		CreatedAt:   r.now().UTC(),
	}
	if digest := keyDigest(params); digest != "" {
		w.Correlation[keyDigestField] = digest
	}
	runID := r.attributeRun(ctx, w, site.RunID)
	// After attribution: the rows it takes belong to the run's chat too.
	if err := r.earlierDispatch(ctx, w, a, params, site); err != nil {
		return nil, err
	}
	// Reserve the stable id before the legacy id. Redispatches can fence the
	// former while an older worker's retry can still discover the latter.
	var stable *core.IntegrationWrite
	if issueKey != "" {
		w.Correlation[issueKeyField] = issueKey
	}
	if site.Dispatch == 1 && site.PriorExecutionKey != "" {
		copy := *w
		stable = &copy
		err = r.createIntent(ctx, stable)
		w.ID = writeID(httpaction.CallSite{ExecutionKey: site.PriorExecutionKey}, m.GetId(), a.GetId(), site.Attempt)
	}
	if err == nil {
		err = r.createIntent(ctx, w)
	}
	if err != nil {
		var cut *CutOffError
		if errors.As(err, &cut) {
			return nil, err
		}
		slog.WarnContext(ctx, "integration write ledger: could not record intent; the call was not made",
			"integration", w.Integration, "action", w.Action, "run_id", site.RunID, "error", err)
		return &httpaction.Result{
			Content:   "Reliant could not record this write before sending it, so nothing was sent. Retry shortly. (" + err.Error() + ")",
			IsError:   true,
			Retryable: true,
		}, nil
	}

	executionSite := site
	if issueKey != "" {
		executionSite.ExecutionKey = issueKey
	}
	res, err := d.inner.RunAuthenticated(ctx, m, a, params, src, executionSite)
	if stable != nil {
		r.settle(ctx, stable, p, res, err)
	}
	if out := r.settle(ctx, w, p, res, err); out.Status == core.IntegrationWriteDone {
		r.linkPR(ctx, w, runID, out.ObjectID)
	}
	return res, err
}

// linkPR links the chat a successful GitHub pr.create was made for to the
// pull request it opened (chat_pr_links), with the run whose step made it.
// Best effort, like attribution: the pull request exists whatever happens
// here, so a failure is logged and nothing else.
func (r *Recorder) linkPR(ctx context.Context, w *core.IntegrationWrite, runID, number string) {
	if r.links == nil || w.ChatID == "" || w.Integration != "github" || w.Action != "pr.create" {
		return
	}
	repo, ok := strings.CutPrefix(w.Scope, "github:")
	n, err := strconv.Atoi(number)
	if !ok || repo == "" || err != nil || n <= 0 {
		return
	}
	ctx, cancel := settleContext(ctx)
	defer cancel()
	if _, err := r.links.LinkRunPR(ctx, w.ChatID, runID, core.PRRef{Provider: core.ChatPRLinkGitHub, Repository: repo, Number: n}); err != nil {
		slog.WarnContext(ctx, "integration write ledger: could not link the pull request to its chat",
			"write_id", w.ID, "chat_id", w.ChatID, "error", err)
	}
}

// settle completes the intent row from the call's outcome. A failure to settle
// is logged and nothing else: the call already happened, and an intent row left
// open still matches its echo by target and content.
func (r *Recorder) settle(ctx context.Context, w *core.IntegrationWrite, p plan, res *httpaction.Result, callErr error) core.IntegrationWriteResult {
	out := core.IntegrationWriteResult{At: r.now().UTC()}
	switch {
	case callErr != nil:
		out.Status = core.IntegrationWriteFailed
		out.Error = callErr.Error()
		// A credential or validation refusal never reached the provider; any
		// other error may have (a timeout after the request was written).
		var ce *httpaction.CredentialError
		out.Ambiguous = !errors.As(callErr, &ce)
	case res == nil:
		out.Status = core.IntegrationWriteFailed
		out.Error = "the call returned no result"
		out.Ambiguous = true
	case res.IsError:
		out.Status = core.IntegrationWriteFailed
		out.Error = res.Content
		out.ConnectionID = res.ConnectionID
		// A 429 or a 4xx changed nothing. A 5xx or a status that never arrived
		// may have.
		out.Ambiguous = res.StatusCode == 0 || res.StatusCode >= 500
	default:
		out.Status = core.IntegrationWriteDone
		out.ConnectionID = res.ConnectionID
		out.Target, out.ObjectID, out.ObjectURL = p.completion(res.Data)
	}
	if out.Ambiguous && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		out.Error = ranOutOfTime + out.Error
	}
	out.Error = truncate(out.Error, 1000)

	ctx, cancel := settleContext(ctx)
	defer cancel()
	if _, err := r.store.CompleteIntegrationWrite(ctx, w.ID, out); err != nil {
		slog.WarnContext(ctx, "integration write ledger: could not settle a write; its intent row stays open",
			"write_id", w.ID, "integration", w.Integration, "action", w.Action, "error", err)
	}
	return out
}

// settleContext is the context a row is settled under: the caller's values, but
// not its cancellation, bounded by settleTimeout.
func settleContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
}

// loadRun reads runID's workflow row, or nil when there is no reader or no
// such row: the id is then read as a chat id.
func (r *Recorder) loadRun(ctx context.Context, runID string) *core.Workflow {
	if r.workflows == nil {
		return nil
	}
	wf, err := r.workflows.LoadWorkflow(ctx, runID)
	if err != nil {
		return nil
	}
	return wf
}

// attributeRun fills in the run a call belongs to, and returns the run's id
// (workflows.id) when runID names a run row, "" when it names a chat. Every
// lookup is best effort: the call's own authentication already resolved the
// owner, and an unresolved field only makes the echo less attributable, never
// the call less correct.
func (r *Recorder) attributeRun(ctx context.Context, w *core.IntegrationWrite, runID string) (run string) {
	if r.runs == nil || runID == "" {
		return ""
	}
	chatID := runID
	if wf := r.loadRun(ctx, runID); wf != nil {
		run = wf.ID
		if wf.ChatID != "" {
			chatID = wf.ChatID
		}
		if wf.OwnerUserID != nil {
			w.UserID = *wf.OwnerUserID
		}
	}
	chat, err := r.runs.GetChat(ctx, chatID)
	if err != nil || chat == nil {
		return
	}
	w.ChatID = chat.ID
	if w.UserID == "" {
		w.UserID = chat.UserID
	}
	if chat.WorkflowName != nil {
		w.WorkflowName = *chat.WorkflowName
	}
	ev, err := r.runs.GetTriggerEventByChatID(ctx, chat.ID)
	if err != nil || ev == nil || ev.TriggerID == nil {
		return
	}
	w.TriggerID = *ev.TriggerID
	if t, err := r.runs.GetTrigger(ctx, *ev.TriggerID); err == nil && t != nil {
		w.TriggerName = triggerName(t)
	}
	return
}

// triggerName is the name a workflow knows a trigger by: the declared trigger's
// name for an activation, the row's own name otherwise.
func triggerName(t *core.Trigger) string {
	if t.WorkflowTrigger != nil && strings.TrimSpace(*t.WorkflowTrigger) != "" {
		return strings.TrimSpace(*t.WorkflowTrigger)
	}
	return t.Name
}

// Prune deletes entries older than Retention. It reports how many.
func (r *Recorder) Prune(ctx context.Context, pruner Pruner) (int64, error) {
	n, err := pruner.PruneIntegrationWrites(ctx, r.now().Add(-Retention))
	if err != nil {
		return 0, fmt.Errorf("prune integration writes: %w", err)
	}
	return n, nil
}

// PruneLoop prunes hourly until ctx is done.
func (r *Recorder) PruneLoop(ctx context.Context, pruner Pruner) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		var n int64
		err := observe.RunRoot(ctx, "writeledger.prune", func(ctx context.Context) error {
			var err error
			n, err = r.Prune(ctx, pruner)
			return err
		})
		if err != nil {
			slog.WarnContext(ctx, "integration write ledger: prune failed", "error", err)
		} else if n > 0 {
			slog.InfoContext(ctx, "integration write ledger: pruned", "rows", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
