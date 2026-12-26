// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/modelprefs"
	wfmodel "github.com/reliant-labs/reliant/internal/workflow/model"
)

// unpayableNoticePrefix keys the inbox notice of a firing skipped for want of a
// model: one per trigger per ISO week, so a person with no credit hears of it,
// not on every firing.
const unpayableNoticePrefix = "unpayable_skipped:"

// aiProvidersLink is where a person adds an AI account.
const aiProvidersLink = "/settings/ai"

// NoticeWriter writes an inbox notice. store.InboxNoticeExtStore satisfies it.
type NoticeWriter interface {
	InsertInboxNotice(ctx context.Context, n *core.InboxNotice) (id string, created bool, err error)
}

// payability is the check before a scheduled firing launches: one none of
// whose workflow's models the owner's sources can serve is skipped with the
// reason, not launched to fail at its first model call.
//
// It judges only the workflow's model inputs, and only when all of them are
// known and unservable: one that can be served leaves the run to decide (a
// workflow may tolerate a failed step), and so does everything it cannot know,
// a model written on a node included. A failed read is never a verdict. (A run
// held to its org's accounts is the exception: see check.)
type payability struct {
	lookup  func(ctx context.Context, scope drivers.Scope) (models.AvailableDrivers, error)
	prefs   modelprefs.SettingsReader
	notices NoticeWriter
	now     func() time.Time
}

// WithPayabilityCheck makes the firer skip a scheduled firing nobody can pay
// for (payability), telling the owner in their Inbox. lookup is
// drivers.LookupAvailableDrivers in production; prefs reads the owner's per-tag
// model preferences, which may name a model their accounts do not list; notices
// may be nil.
func (f *Firer) WithPayabilityCheck(lookup func(ctx context.Context, scope drivers.Scope) (models.AvailableDrivers, error), prefs modelprefs.SettingsReader, notices NoticeWriter) *Firer {
	f.payable = &payability{lookup: lookup, prefs: prefs, notices: notices, now: time.Now}
	return f
}

// unpayable is why a firing was skipped.
type unpayable struct {
	// detail is the one-line reason, recorded on the firing and sent as the
	// notice's body.
	detail string
	// title and workflow name the workflow for the notice.
	title, workflow string
}

// check is why spec, trigger's firing of decl (nil for an ad hoc trigger),
// cannot be paid for, or nil when it can, or when that cannot be told.
//
// A run limited to its org's accounts is the launcher's to refuse
// (launch.ErrNoOrgAccount): that pauses the trigger and tells the org's admins,
// who are who can fix it, which a skip here would prevent. Except for an
// activation nobody chose (Declaration.EnabledByDefault): the admins should not
// hear of it, and a pause would outlast the account that fixes it. That one is
// judged by the launcher's own rule, so that nothing it would refuse gets
// through: any one unservable model.
//
// It costs no read for a workflow with no model input (the definition is the
// one the fire already resolved), and one account lookup for one with any,
// however many it has.
func (p *payability) check(ctx context.Context, workflows WorkflowResolver, trigger *core.Trigger, decl *Declaration, spec launch.Spec) *unpayable {
	orgOnly := trigger.UnattendedFunding.OrgOnly()
	if p == nil || p.lookup == nil || workflows == nil || (orgOnly && (decl == nil || !decl.EnabledByDefault)) {
		return nil
	}
	wf, err := resolveTriggerWorkflow(ctx, workflows, trigger)
	if err != nil {
		return nil
	}
	selectors, known := modelInputValues(wf.GetInputs(), spec)
	if !known || len(selectors) == 0 {
		return nil
	}

	// The scope the run would spend in.
	scope := drivers.Scope{UserID: trigger.UserID, UnattendedAnySource: !orgOnly}
	if trigger.OrgID != nil {
		scope.OrgID = *trigger.OrgID
	}
	var available *models.AvailableDrivers
	lookupOnce := func(ctx context.Context, scope drivers.Scope) (models.AvailableDrivers, error) {
		if available == nil {
			got, err := p.lookup(ctx, scope)
			if err != nil {
				return got, err
			}
			available = &got
		}
		return *available, nil
	}
	prefs := sync.OnceValues(func() (map[string]modelprefs.TagPrefs, error) {
		return modelprefs.LoadAll(ctx, p.prefs, scope.UserID)
	})
	var labels []string
	for _, selector := range selectors {
		label, unserved, err := launch.UnservedModel(ctx, lookupOnce, scope, selector)
		if err != nil {
			logging.WarnContext(ctx, "could not read the owner's AI accounts; firing the schedule anyway", "trigger_id", trigger.ID, "error", err)
			return nil
		}
		if scope.OrgFundedOnly() {
			// A model the org's policy refused is the launcher's to say.
			if !unserved || policyRefuses(ctx, scope, *available, selector) {
				continue
			}
		} else if !unserved || runDecides(ctx, scope, *available, selector, prefs) {
			return nil
		}
		if !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	if len(labels) == 0 {
		return nil
	}

	title := wf.GetTitle()
	if title == "" {
		title = wf.GetName()
	}
	needs := strings.Join(labels, " or ")
	detail := fmt.Sprintf("Skipped: none of your AI accounts or Reliant credit can run %s (it needs %s). "+
		"Add one in Settings › AI providers or Billing, or pause this automation.", title, needs)
	if scope.OrgFundedOnly() {
		detail = fmt.Sprintf("Skipped: your organization has no AI account that can run %s (it needs %s). "+
			"An organization admin can add one, or you can pause this automation.", title, needs)
	}
	return &unpayable{title: title, workflow: wf.GetName(), detail: detail}
}

// modelInputValues is the value each of the workflow's model inputs would run
// with: the firing's param, else the input's default. known is false when one
// of them cannot be told from here: it has no value, or a preset may set it.
func modelInputValues(inputs map[string]*reliantv1.Input, spec launch.Spec) (values []any, known bool) {
	all := wfmodel.AllInputs(inputs)
	paths := make([]string, 0, len(all))
	for path, input := range all {
		if wfmodel.GetInputType(input) == "model" {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	for _, path := range paths {
		var value any
		if group, name, grouped := strings.Cut(path, "."); grouped {
			value = spec.Params[group].GetStructValue().GetFields()[name].AsInterface()
		} else {
			value = spec.Params[path].AsInterface()
		}
		if value == nil && len(spec.Presets) == 0 {
			value = wfmodel.GetInputDefault(all[path])
		}
		if value == nil || value == "" {
			return nil, false
		}
		values = append(values, value)
	}
	return values, true
}

// modelSelector reads a model input's value.
func modelSelector(value any) (models.ModelSelector, bool) {
	var selector models.ModelSelector
	data, err := json.Marshal(value)
	if err != nil {
		return selector, false
	}
	if err := json.Unmarshal(data, &selector); err != nil {
		return selector, false
	}
	return selector, true
}

// policyRefuses reports whether the org's policy is why nothing serves value:
// the launch pauses the trigger with the policy's own reason.
func policyRefuses(ctx context.Context, scope drivers.Scope, available models.AvailableDrivers, value any) bool {
	selector, ok := modelSelector(value)
	return ok && drivers.OrgPolicyRefusal(ctx, scope, available, selector, false) != nil
}

// runDecides reports whether a selector no listed account serves may still run,
// or fails for a reason the run states better than a skip would. tagPrefs
// reads the owner's per-tag model preferences.
func runDecides(ctx context.Context, scope drivers.Scope, available models.AvailableDrivers, value any, tagPrefs func() (map[string]modelprefs.TagPrefs, error)) bool {
	// The org gives the person an account: it may be unreadable just now, or
	// wait on its admins, so this is not "nothing to pay with".
	if available.OrgGave || policyRefuses(ctx, scope, available, value) {
		return true
	}
	selector, ok := modelSelector(value)
	if !ok || (selector.ID == "" && len(selector.Tags) == 0) {
		return true
	}
	registry := models.MustGetRegistry()
	if id, _, _ := strings.Cut(selector.ID, "@"); id != "" {
		if _, ok := registry.GetDefinition(id); !ok {
			return true // no such model: the run says so
		}
	}
	// The owner's preference for the tag may name a model of their own
	// machine, or one the tag does not list; the run uses it first.
	prefs, err := tagPrefs()
	if err != nil && prefs == nil {
		return true
	}
	pref := prefs[modelprefs.TagFor(selector)]
	if pref.IsLocalModel() {
		return true
	}
	if pref.ModelID == "" {
		return false
	}
	var providers []string
	for id, cfg := range available.Drivers {
		if cfg.IsConfigured() {
			providers = append(providers, string(id))
		}
	}
	return len(providers) > 0 && pref.PreferredModel(registry.WithAvailability(available.Availability), selector, providers) != nil
}

// notify tells trigger's owner a firing was skipped, at most once a week.
func (p *payability) notify(ctx context.Context, trigger *core.Trigger, skipped *unpayable) {
	if p.notices == nil {
		return
	}
	now := p.now().UTC()
	year, week := now.ISOWeek()
	n := &core.InboxNotice{
		ID: uuid.NewString(), UserID: trigger.UserID, SenderUserID: trigger.UserID, OrgID: trigger.OrgID,
		ProjectID: trigger.ProjectID, WorkflowName: skipped.workflow,
		Title:     skipped.title + " was skipped",
		BodyMD:    skipped.detail,
		Link:      aiProvidersLink,
		DedupeKey: fmt.Sprintf("%s%s:%d-W%02d", unpayableNoticePrefix, trigger.ID, year, week),
		CreatedAt: now,
		ExpiresAt: now.Add(7 * 24 * time.Hour),
	}
	if _, _, err := p.notices.InsertInboxNotice(ctx, n); err != nil {
		logging.WarnContext(ctx, "could not tell the owner their automation was skipped", "trigger_id", trigger.ID, "error", err)
	}
}
