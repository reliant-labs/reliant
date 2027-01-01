// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// A built-in workflow's declared trigger marked `enabled_by_default` is turned
// on once for each person, as an ordinary activation of it: the same row, the
// same validation and the same controls as one they enabled themselves.
//
// A person is decided about such a trigger, and left as they are, when they
// have any trigger of its workflow or either of two user settings:
//
//   - defaultOffKey: they removed a trigger of the workflow. Written in the
//     transaction that removes the row, under the lock a look decides under,
//     so a delete is never undone by a concurrent look.
//   - defaultOnKey: it was turned on for them, or a look found they already
//     run the workflow. "Once" holds however the row later goes, a purged
//     project (which cascades to its triggers) included.
//
// Pausing needs nothing of its own: the row stays.

// DefaultDecisions records who is decided about which default trigger, and
// holds the lock the deciding happens under. store.SettingExtStore satisfies
// it.
type DefaultDecisions interface {
	// GetSetting is an error satisfying svcerr.IsNotFound when the user has
	// not set key.
	GetSetting(ctx context.Context, userID string, projectID *string, key string) (*core.Setting, error)
	ClaimSetting(ctx context.Context, s *core.Setting) (bool, error)
	HoldDefaultTriggers(ctx context.Context, userID string) (func(), error)
	LockDefaultTriggers(ctx context.Context, userID string) error
}

// RecentProjects lists a person's projects, most recently active first.
// store.ProjectExtStore satisfies it.
type RecentProjects interface {
	ListProjects(ctx context.Context, filters core.ProjectFilters) ([]*core.Project, error)
}

// Notices writes an inbox notice. store.InboxNoticeExtStore satisfies it.
type Notices interface {
	InsertInboxNotice(ctx context.Context, n *core.InboxNotice) (id string, created bool, err error)
}

const (
	// defaultOffPrefix and defaultOnPrefix key, per declared trigger, the two
	// settings that mark a person decided about it; the second also dedupes
	// the one notice that says it was turned on.
	defaultOffPrefix = "default_trigger.off:"
	defaultOnPrefix  = core.DefaultTriggerOnPrefix

	// defaultProjectCandidates bounds how many of the person's projects are
	// tried for one they may still work in.
	defaultProjectCandidates = 10

	defaultNoticeTTL = 30 * 24 * time.Hour
)

// offKey is the user-level setting that says the person removed d.
func (d defaultTrigger) offKey() string {
	return defaultOffPrefix + d.ref + "#" + d.trigger.GetName()
}

// onKey is the user-level setting that says d is already on for the person,
// or was.
func (d defaultTrigger) onKey() string { return defaultOnPrefix + d.ref + "#" + d.trigger.GetName() }

// defaultTrigger is one declared trigger that is on by default.
type defaultTrigger struct {
	// ref is what an activation of it names as its workflow.
	ref      string
	workflow string
	title    string
	trigger  *reliantv1.WorkflowTrigger
}

// builtinDefaultTriggers reads the triggers that are on by default from the
// workflows that ship with Reliant. Only theirs are ever acted on: a person's
// or a project's workflow runs once somebody enables it.
var builtinDefaultTriggers = sync.OnceValues(func() ([]defaultTrigger, error) {
	entries, err := builtin.BuiltinWorkflowsFS.ReadDir(".")
	if err != nil {
		return nil, fmt.Errorf("list built-in workflows: %w", err)
	}
	var out []defaultTrigger
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".yaml")
		if entry.IsDir() || !ok {
			continue
		}
		ref := "builtin://" + name
		resolved, err := workflowref.Resolve(ref, workflowref.Sources{})
		if err != nil {
			return nil, fmt.Errorf("read built-in workflow %s: %w", name, err)
		}
		out = append(out, defaultTriggersOf(ref, resolved.Workflow)...)
	}
	return out, nil
})

// defaultTriggersOf is wf's declared triggers that are on by default.
func defaultTriggersOf(ref string, wf *reliantv1.Workflow) []defaultTrigger {
	var out []defaultTrigger
	for _, wt := range wf.GetTriggers() {
		if !wt.GetEnabledByDefault() || triggers.IsDeprecated(wt) {
			continue
		}
		title := strings.TrimSpace(wf.GetTitle())
		if title == "" {
			title = wf.GetName()
		}
		out = append(out, defaultTrigger{ref: ref, workflow: wf.GetName(), title: title, trigger: wt})
	}
	return out
}

// EnsureDefaultTriggers turns on, once, each default trigger the person ctx is
// bound to is undecided about, in their most recently active project, with no
// machine, and tells them with one inbox notice. It is safe to repeat and to
// run on several replicas at once.
//
// settled reports that nothing is left to do for them; it is false while one
// waits for something of theirs (a project), so a later call looks again.
func (s *Service) EnsureDefaultTriggers(ctx context.Context) (settled bool, err error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return false, errors.New("ensure default triggers: no user on the context")
	}
	if s.deps.RecentProjects == nil {
		return true, nil // this process turns nothing on
	}
	defaults, err := s.defaults()
	if err != nil || len(defaults) == 0 {
		return err == nil, err
	}
	// Almost everybody is marked: they cost two reads and no lock.
	if unmarked, err := s.unmarkedDefaults(ctx, userID, defaults); err != nil || len(unmarked) == 0 {
		return err == nil, err
	}
	release, err := s.deps.DefaultDecisions.HoldDefaultTriggers(ctx, userID)
	if err != nil {
		return false, fmt.Errorf("lock default triggers: %w", err)
	}
	defer release()

	// Read again under the lock: another replica may have turned one on, or
	// the person deleted one.
	unmarked, err := s.unmarkedDefaults(ctx, userID, defaults)
	if err != nil {
		return false, err
	}
	mine, err := s.deps.Triggers.ListTriggersForUser(ctx, core.TriggerFilters{UserID: userID})
	if err != nil {
		return false, fmt.Errorf("list triggers: %w", err)
	}
	settled = true
	var errs []error
	for _, d := range unmarked {
		running := false
		for _, t := range mine {
			if sameWorkflowRef(t.Workflow, d.ref) {
				running = true
				break
			}
		}
		if !running {
			created, err := s.enableByDefault(ctx, userID, d, mine)
			if err != nil {
				errs = append(errs, fmt.Errorf("turn on %s of %s: %w", d.trigger.GetName(), d.ref, err))
				continue
			}
			if !created {
				logging.InfoContext(ctx, "a default trigger waits for a project to run in", "user_id", userID, "workflow", d.ref)
				settled = false
				continue
			}
		}
		if err := s.markDefault(ctx, userID, d.onKey()); err != nil {
			errs = append(errs, err)
		}
	}
	return settled && len(errs) == 0, errors.Join(errs...)
}

// enableByDefault creates the person's activation of d through the path every
// activation takes. created is false when they have no project to run it in.
func (s *Service) enableByDefault(ctx context.Context, userID string, d defaultTrigger, mine []*core.Trigger) (created bool, err error) {
	projectID, err := s.defaultProject(ctx, userID)
	if err != nil || projectID == "" {
		return false, err
	}
	msg := &reliantv1.EnableWorkflowRequest{Workflow: d.ref, ProjectId: projectID, NoMachine: true, NamePrefix: d.title}
	taken := map[string]bool{}
	for _, t := range mine {
		if t.ProjectID == projectID {
			taken[t.Name] = true
		}
	}
	name := s.activationPrefix(msg, []*reliantv1.WorkflowTrigger{d.trigger}, nil, nil, taken) + " · " + d.trigger.GetName()
	def, err := s.workflowActivationDefinition(d.trigger, msg, name, nil)
	if err != nil {
		return false, err
	}
	resp, err := s.CreateTrigger(ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: def}))
	if err != nil {
		return false, err
	}
	logging.InfoContext(ctx, "turned on a default trigger", "user_id", userID, "workflow", d.ref, "trigger_id", resp.Msg.GetTrigger().GetId())
	s.noticeDefaultOn(ctx, userID, projectID, d, resp.Msg.GetTrigger().GetId())
	return true, nil
}

// defaultProject is the person's most recently active project they may work
// in, or "" when they have none.
func (s *Service) defaultProject(ctx context.Context, userID string) (string, error) {
	if s.deps.RecentProjects == nil {
		return "", nil
	}
	projects, err := s.deps.RecentProjects.ListProjects(ctx, core.ProjectFilters{UserID: userID, Limit: defaultProjectCandidates})
	if err != nil {
		return "", fmt.Errorf("list projects: %w", err)
	}
	for _, p := range projects {
		_, err := s.deps.Projects.GetProjectWithUserCheck(ctx, p.ID, userID)
		if err == nil {
			return p.ID, nil
		}
		if !svcerr.IsNotFound(err) {
			return "", fmt.Errorf("check project: %w", err)
		}
	}
	return "", nil
}

// noticeDefaultOn tells the person, once, that a workflow was turned on for
// them. A notice that cannot be written is logged: the trigger itself is on.
func (s *Service) noticeDefaultOn(ctx context.Context, userID, projectID string, d defaultTrigger, triggerID string) {
	if s.deps.Notices == nil {
		return
	}
	body := strings.TrimSpace(d.trigger.GetDescription())
	if body != "" {
		body += "\n\n"
	}
	body += "Change, pause or delete it in Automations.\n\n" +
		"Each run is on your own billing, like any chat: its model calls use your AI accounts or Reliant credits."
	now := time.Now().UTC()
	n := &core.InboxNotice{
		ID: uuid.NewString(), UserID: userID, SenderUserID: userID, ProjectID: projectID,
		WorkflowName: d.workflow,
		Title:        d.title + " is on",
		BodyMD:       body,
		Link:         automationLink(triggerID),
		DedupeKey:    d.onKey(),
		CreatedAt:    now,
		ExpiresAt:    now.Add(defaultNoticeTTL),
	}
	if _, _, err := s.deps.Notices.InsertInboxNotice(ctx, n); err != nil {
		logging.WarnContext(ctx, "could not tell the person a workflow was turned on for them", "workflow", d.ref, "error", err)
	}
}

// automationLink is the app's page of one automation (the web app's
// automationPath).
func automationLink(triggerID string) string { return core.AutomationPathPrefix + triggerID }

// unmarkedDefaults is the defaults neither setting marks the person decided
// about.
func (s *Service) unmarkedDefaults(ctx context.Context, userID string, defaults []defaultTrigger) ([]defaultTrigger, error) {
	var out []defaultTrigger
next:
	for _, d := range defaults {
		for _, key := range []string{d.offKey(), d.onKey()} {
			_, err := s.deps.DefaultDecisions.GetSetting(ctx, userID, nil, key)
			if err == nil {
				continue next
			}
			if !svcerr.IsNotFound(err) {
				return nil, fmt.Errorf("read the decision %s: %w", key, err)
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// markDefault writes one of the settings that mark a person decided.
func (s *Service) markDefault(ctx context.Context, userID, key string) error {
	now := time.Now().UTC()
	if _, err := s.deps.DefaultDecisions.ClaimSetting(ctx, &core.Setting{
		ID: uuid.NewString(), UserID: userID, Key: key, Value: "true",
		ValueType: "bool", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		return fmt.Errorf("record the decision %s: %w", key, err)
	}
	return nil
}

// declineDefaults records, in the caller's transaction, that the person no
// longer wants workflow's default triggers turned on: the caller is about to
// remove their trigger of it.
func (s *Service) declineDefaults(ctx context.Context, userID, workflow string) error {
	declined, err := s.defaultsOfWorkflow(workflow)
	if err != nil || len(declined) == 0 {
		return err
	}
	if err := s.deps.DefaultDecisions.LockDefaultTriggers(ctx, userID); err != nil {
		return err
	}
	for _, d := range declined {
		if err := s.markDefault(ctx, userID, d.offKey()); err != nil {
			return err
		}
	}
	return nil
}

// defaultsOfWorkflow is the default triggers of the workflow ref names.
func (s *Service) defaultsOfWorkflow(ref string) ([]defaultTrigger, error) {
	all, err := s.defaults()
	if err != nil {
		return nil, err
	}
	var out []defaultTrigger
	for _, d := range all {
		if sameWorkflowRef(ref, d.ref) {
			out = append(out, d)
		}
	}
	return out, nil
}
