// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// The daily brief (builtin://daily-brief) as a person has it: one schedule
// trigger of their own, the one this file defines. Onboarding's brief step
// (ChooseDailyBrief) and the one-time default for existing people
// (EnsureDefaultBrief) create the same trigger from briefDefinition, and
// Settings › Daily brief (frontends/web/src/lib/dailyBrief.ts) edits it.
// What the person decided is one user-level setting, BriefChoiceSettingKey:
// once it holds anything the brief is never turned on for them again
// without their asking, and turning it off writes "off".

const (
	// BriefWorkflow is the workflow every brief trigger runs.
	BriefWorkflow = triggers.BriefWorkflow
	// BriefTriggerName names the trigger; Settings recognises a fork of the
	// workflow by it.
	BriefTriggerName = "Daily brief"
	// briefPrompt and briefCron are daily-brief.yaml's declared `daily`
	// trigger's (pinned by TestBriefDefinitionMatchesTheDeclaredTrigger):
	// the person's own trigger moves only the time zone.
	briefPrompt = "Write my daily brief."
	briefCron   = "0 8 * * 1-5"

	// BriefChoiceSettingKey is the user-level setting that records what was
	// decided about a person's brief.
	BriefChoiceSettingKey = "daily_brief.choice"
	// BriefChoiceOn: the person turned it on (onboarding's brief step).
	BriefChoiceOn = "on"
	// BriefChoiceOff: the person turned it off (onboarding, or pausing or
	// deleting their brief trigger). Never undone by the server.
	BriefChoiceOff = "off"
	// BriefChoiceAuto: the server turned it on, once (EnsureDefaultBrief).
	BriefChoiceAuto = "auto"
	// BriefChoiceKept: the person already had a brief when the server looked.
	BriefChoiceKept = "kept"

	// briefNoticeKey is the inbox notice EnsureDefaultBrief sends, once.
	briefNoticeKey = "daily_brief_auto_enabled"
	// BriefSettingsPath is Settings › Daily brief.
	BriefSettingsPath = "/settings/daily-brief"
)

// briefSourceIntegrations are the brief's outside sources a new brief reads
// once the person has connected them, in daily-brief.yaml's section order.
// Pull requests are left for the person to turn on: GitHub is connected for
// other reasons far more often than to be briefed on.
var briefSourceIntegrations = []struct{ section, integration string }{
	{"email", "gmail"},
	{"calendar", "google_calendar"},
}

// BriefChoices stores what was decided about a person's brief: the
// BriefChoiceSettingKey setting. store.SettingExtStore satisfies it.
type BriefChoices interface {
	// GetSetting is an error satisfying svcerr.IsNotFound when the user has
	// not set key.
	GetSetting(ctx context.Context, userID string, projectID *string, key string) (*core.Setting, error)
	LockBriefDecision(ctx context.Context, userID string) (func(), error)
	UpsertSetting(ctx context.Context, s *core.Setting) error
}

// BriefProjects lists a person's projects, most recently active first.
// store.ProjectExtStore satisfies it.
type BriefProjects interface {
	ListProjects(ctx context.Context, filters core.ProjectFilters) ([]*core.Project, error)
}

// BriefNotices writes the one inbox notice that tells a person their brief
// was turned on. store.InboxNoticeExtStore satisfies it.
type BriefNotices interface {
	InsertInboxNotice(ctx context.Context, n *core.InboxNotice) (id string, created bool, err error)
}

// IsBriefTrigger reports whether t runs a person's daily brief: a schedule
// trigger of the built-in, or (a fork) one named as the brief.
func IsBriefTrigger(t *core.Trigger) bool {
	return t != nil && t.Kind == core.TriggerKindSchedule && (t.Workflow == BriefWorkflow || t.Name == BriefTriggerName)
}

// BriefTimezone is tz when it is an IANA zone this server knows, else UTC.
func BriefTimezone(tz string) string {
	tz = strings.TrimSpace(tz)
	if tz == "" || tz == "Local" {
		return "UTC"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return "UTC"
	}
	return tz
}

// briefDefinition is the default brief: weekdays at 08:00 in tz, with no
// machine (it reads integrations and Reliant's runs on Reliant's servers),
// every run on the person's own billing like any chat, and the workflow's
// own model.
func briefDefinition(projectID, tz string, sections []string) (*reliantv1.TriggerDefinition, error) {
	values := make([]any, 0, len(sections))
	for _, s := range sections {
		values = append(values, s)
	}
	list, err := structpb.NewList(values)
	if err != nil {
		return nil, fmt.Errorf("daily brief sections: %w", err)
	}
	return &reliantv1.TriggerDefinition{
		Name:      BriefTriggerName,
		ProjectId: projectID,
		Enabled:   proto.Bool(true),
		Workflow:  BriefWorkflow,
		Presets:   map[string]string{},
		Params:    map[string]*structpb.Value{"sections": structpb.NewListValue(list)},
		Message:   briefPrompt,
		NoMachine: true,
		Source: &reliantv1.TriggerDefinition_Schedule{Schedule: &reliantv1.ScheduleSource{
			Cron:     []string{briefCron},
			Timezone: BriefTimezone(tz),
			Overlap:  reliantv1.TriggerOverlapPolicy_TRIGGER_OVERLAP_POLICY_SKIP,
		}},
	}, nil
}

// briefSections is what a new brief reads: Reliant's own runs, and each
// outside source once userID has a working connection to it, so a new brief
// never opens with "not connected" lines. A connection that cannot be read
// leaves its source off.
func (s *Service) briefSections(ctx context.Context, userID string) []string {
	sections := []string{"work"}
	for _, src := range briefSourceIntegrations {
		conn, err := s.deps.Repo.DefaultConnection(ctx, userID, src.integration)
		if err == nil && conn != nil && conn.Status == core.ConnectionStatusActive {
			sections = append(sections, src.section)
		}
	}
	return sections
}

// briefTrigger is userID's brief trigger, an enabled one before a paused one,
// or nil.
func (s *Service) briefTrigger(ctx context.Context, userID string) (*core.Trigger, error) {
	all, err := s.deps.Triggers.ListTriggersForUser(ctx, core.TriggerFilters{UserID: userID})
	if err != nil {
		return nil, err
	}
	var paused *core.Trigger
	for _, t := range all {
		if !IsBriefTrigger(t) {
			continue
		}
		if t.Enabled {
			return t, nil
		}
		if paused == nil {
			paused = t
		}
	}
	return paused, nil
}

// createBrief creates the default brief for the caller in projectID.
func (s *Service) createBrief(ctx context.Context, userID, projectID, tz string) (*reliantv1.Trigger, error) {
	def, err := briefDefinition(projectID, tz, s.briefSections(ctx, userID))
	if err != nil {
		return nil, err
	}
	resp, err := s.CreateTrigger(ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: def}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetTrigger(), nil
}

// recordBriefChoice writes what was decided about userID's brief.
func (s *Service) recordBriefChoice(ctx context.Context, userID, choice string) error {
	if s.deps.BriefChoices == nil {
		return nil
	}
	now := time.Now().UTC()
	return s.deps.BriefChoices.UpsertSetting(ctx, &core.Setting{
		ID: uuid.NewString(), UserID: userID, Key: BriefChoiceSettingKey, Value: choice,
		ValueType: "string", CreatedAt: now, UpdatedAt: now,
	})
}

// ownedTriggerForBriefDecision holds the owner's decision lock through a
// mutation and its choice write. Re-read after waiting so updates never use a
// definition from before another decision. Lock even non-briefs: an update may
// change a schedule into a brief.
func (s *Service) ownedTriggerForBriefDecision(ctx context.Context, id string) (*core.Trigger, func(), error) {
	trigger, err := s.ownedTrigger(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if s.deps.BriefChoices == nil {
		return trigger, func() {}, nil
	}
	release, err := s.deps.BriefChoices.LockBriefDecision(ctx, trigger.UserID)
	if err != nil {
		return nil, nil, svcerr.Wrap(err)
	}
	trigger, err = s.ownedTrigger(ctx, id)
	if err != nil {
		release()
		return nil, nil, err
	}
	return trigger, release, nil
}

// noteBriefTurnedOff records that t's owner turned their brief off when t is
// their brief: pausing or deleting it is a no the server never undoes. It
// never fails the call that turned it off.
func (s *Service) noteBriefTurnedOff(ctx context.Context, t *core.Trigger) {
	if !IsBriefTrigger(t) {
		return
	}
	if err := s.recordBriefChoice(ctx, t.UserID, BriefChoiceOff); err != nil {
		logging.WarnContext(ctx, "could not record that the daily brief was turned off", "trigger_id", t.ID, "error", err)
	}
}

// DefaultBriefOutcome is what EnsureDefaultBrief did.
type DefaultBriefOutcome string

const (
	// DefaultBriefCreated: the brief was turned on, and the person told.
	DefaultBriefCreated DefaultBriefOutcome = "created"
	// DefaultBriefDecided: the person's brief was already decided (on, off,
	// turned on before, or kept): nothing changed.
	DefaultBriefDecided DefaultBriefOutcome = "decided"
	// DefaultBriefKept: the person already had a brief trigger; it is left
	// as it is, and recorded so it is not looked at again.
	DefaultBriefKept DefaultBriefOutcome = "kept"
	// DefaultBriefNoProject: the person has no project to run it in yet.
	DefaultBriefNoProject DefaultBriefOutcome = "no_project"
	// DefaultBriefUnavailable: this deployment has nowhere to record the
	// choice, so nothing is turned on.
	DefaultBriefUnavailable DefaultBriefOutcome = "unavailable"
)

// Final reports whether o settles the person's brief for good: nothing later
// changes the answer, so it need not be asked again.
func (o DefaultBriefOutcome) Final() bool {
	return o == DefaultBriefCreated || o == DefaultBriefDecided || o == DefaultBriefKept || o == DefaultBriefUnavailable
}

// EnsureDefaultBrief turns the daily brief on, once, for the person ctx is
// bound to who never decided about it: someone who onboarded before the
// brief existed. A per-user database lock serializes creation and explicit
// choices across processes. Only a completed creation settles the answer;
// losing the process releases the lock, so a later ensure can recover.
// It never touches a person who turned the brief off or already has a brief.
//
// The brief runs weekdays at 08:00 in timezone (the browser's, when the
// caller knows it), else in the zone of the person's newest schedule trigger,
// else UTC, in their most recently active project. The person is told once,
// with an inbox notice. A brief it turned on in UTC, untouched since, moves
// to timezone when a later caller knows it (repairBriefTimezone).
func (s *Service) EnsureDefaultBrief(ctx context.Context, timezone string) (DefaultBriefOutcome, error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return "", errors.New("ensure daily brief: no user on the context")
	}
	prefs := s.deps.BriefChoices
	if prefs == nil || s.deps.BriefProjects == nil {
		return DefaultBriefUnavailable, nil
	}
	release, err := prefs.LockBriefDecision(ctx, userID)
	if err != nil {
		return "", fmt.Errorf("lock the daily brief decision: %w", err)
	}
	defer release()
	if choice, err := prefs.GetSetting(ctx, userID, nil, BriefChoiceSettingKey); err == nil {
		if choice.Value != BriefChoiceAuto {
			return DefaultBriefDecided, nil
		}
		// Older servers persisted auto before creating the trigger. Recover
		// that abandoned claim rather than treating it as a settled answer.
		existing, err := s.briefTrigger(ctx, userID)
		if err != nil {
			return "", fmt.Errorf("read the daily brief: %w", err)
		}
		if existing != nil {
			if err := s.repairBriefTimezone(ctx, existing, timezone); err != nil {
				return "", fmt.Errorf("move the daily brief to %s: %w", timezone, err)
			}
			return DefaultBriefDecided, nil
		}
	} else if !svcerr.IsNotFound(err) {
		return "", fmt.Errorf("read the daily brief choice: %w", err)
	}
	all, err := s.deps.Triggers.ListTriggersForUser(ctx, core.TriggerFilters{UserID: userID})
	if err != nil {
		return "", fmt.Errorf("list triggers: %w", err)
	}
	for _, t := range all {
		if IsBriefTrigger(t) {
			if err := s.recordBriefChoice(ctx, userID, BriefChoiceKept); err != nil {
				return "", fmt.Errorf("record the daily brief kept: %w", err)
			}
			return DefaultBriefKept, nil
		}
	}
	projects, err := s.deps.BriefProjects.ListProjects(ctx, core.ProjectFilters{UserID: userID, Limit: 1})
	if err != nil {
		return "", fmt.Errorf("list projects: %w", err)
	}
	if len(projects) == 0 {
		return DefaultBriefNoProject, nil
	}
	tz := BriefTimezone(timezone)
	if strings.TrimSpace(timezone) == "" {
		tz = storedTimezone(all)
	}

	if _, err := s.createBrief(ctx, userID, projects[0].ID, tz); err != nil {
		return "", fmt.Errorf("create the daily brief: %w", err)
	}
	if err := s.recordBriefChoice(ctx, userID, BriefChoiceAuto); err != nil {
		return "", fmt.Errorf("record the daily brief created: %w", err)
	}
	s.noticeBriefOn(ctx, userID, projects[0].ID, tz, time.Now().UTC())
	return DefaultBriefCreated, nil
}

// storedTimezone is the zone of the newest schedule trigger in all that
// names one, else UTC: the closest thing to a time zone a person has stored.
func storedTimezone(all []*core.Trigger) string {
	var newest *core.Trigger
	var tz string
	for _, t := range all {
		if t.Kind != core.TriggerKindSchedule {
			continue
		}
		var cfg core.ScheduleConfig
		if err := json.Unmarshal(t.Config, &cfg); err != nil || strings.TrimSpace(cfg.Timezone) == "" {
			continue
		}
		if newest == nil || t.UpdatedAt.After(newest.UpdatedAt) {
			newest, tz = t, cfg.Timezone
		}
	}
	return BriefTimezone(tz)
}

// repairBriefTimezone moves a brief the server turned on (BriefChoiceAuto) in
// UTC, because it did not know the person's zone then, to timezone, the
// caller's: older servers fell back to UTC when the first request they saw
// carried no zone, and the choice they recorded is final. It moves only a
// trigger that is still exactly what the server created (the built-in's own
// schedule at briefCron in UTC), so a time or zone the person set is never
// changed, and only to a zone this server knows that is not UTC. The caller
// holds the person's brief decision lock; the move goes through the update
// path, so the schedule itself is rescheduled, not only the row.
func (s *Service) repairBriefTimezone(ctx context.Context, brief *core.Trigger, timezone string) error {
	tz := BriefTimezone(timezone)
	if tz == "UTC" || !isServerCreatedBrief(brief) {
		return nil
	}
	existing, err := s.ownedTrigger(ctx, brief.ID)
	if err != nil {
		return err
	}
	if !isServerCreatedBrief(existing) {
		return nil
	}
	current, err := triggers.ToProto(existing, nil, nil, nil)
	if err != nil {
		return err
	}
	def := triggers.StoredDefinition(current)
	// Unspecified: unchanged, whatever the trigger acts as.
	def.ActingIdentity = reliantv1.ActingIdentity_ACTING_IDENTITY_UNSPECIFIED
	sched := proto.Clone(current.GetSchedule()).(*reliantv1.ScheduleSource)
	sched.Timezone = tz
	def.Source = &reliantv1.TriggerDefinition_Schedule{Schedule: sched}
	if _, err := s.updateTrigger(ctx, existing, def, false); err != nil {
		return err
	}
	logging.InfoContext(ctx, "moved the daily brief the server turned on in UTC to the person's time zone", "trigger_id", existing.ID, "timezone", tz)
	return nil
}

// isServerCreatedBrief reports whether t is the built-in brief with the
// schedule briefDefinition gives it when it knows no zone: briefCron in UTC.
func isServerCreatedBrief(t *core.Trigger) bool {
	if t == nil || t.Kind != core.TriggerKindSchedule || t.Workflow != BriefWorkflow || t.WorkflowTrigger != nil {
		return false
	}
	var cfg core.ScheduleConfig
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return false
	}
	return len(cfg.Cron) == 1 && cfg.Cron[0] == briefCron && cfg.Interval == "" && cfg.Timezone == "UTC"
}

// noticeBriefOn tells userID, once, that their brief was turned on. A notice
// that cannot be written is logged: the brief itself is on.
func (s *Service) noticeBriefOn(ctx context.Context, userID, projectID, tz string, now time.Time) {
	if s.deps.BriefNotices == nil {
		return
	}
	n := &core.InboxNotice{
		ID: uuid.NewString(), UserID: userID, SenderUserID: userID, ProjectID: projectID,
		WorkflowName: "daily-brief",
		Title:        "Your daily brief is on",
		BodyMD:       BriefOnNotice(tz),
		Link:         BriefSettingsPath,
		DedupeKey:    briefNoticeKey,
		CreatedAt:    now,
		ExpiresAt:    now.Add(30 * 24 * time.Hour),
	}
	if _, _, err := s.deps.BriefNotices.InsertInboxNotice(ctx, n); err != nil {
		logging.WarnContext(ctx, "could not tell the person their daily brief is on", "error", err)
	}
}

// BriefOnNotice is the notice's text.
func BriefOnNotice(tz string) string {
	return fmt.Sprintf("Your daily brief is on: weekdays at 08:00 %s. Change or turn it off in Settings › Daily brief.\n\n"+
		"Each brief runs on your own billing, like any chat: its model calls use your AI accounts or Reliant credits.", tz)
}
