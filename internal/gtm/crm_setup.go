// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// An HTTP connector's setup (CRMSetup, the mapping's setup block): what the
// sync's deal stage rows need the CRM to have. The stage map's stages exist
// on the deals' pipeline, and the deals' owner is a member GTM knows the
// CRM's id of.
//
// GTM never calls the CRM. The CRM sync workflow (gtm-crm-sync) does,
// through the org's saved HTTP connection (its crm_connection input; the key
// never leaves the connection), and asks GTM (plan_gtm_crm_setup) what to
// do: first whether a setup is needed and which reads to make; then, with
// the CRM's answers, which stages to create and who the owner is; then,
// with fresh answers after the creates, it records the setup's state when
// nothing is left to create. It only ever adds: a stage the CRM has,
// archived or not, is never recreated, renamed or reordered, and nothing is
// deleted, so running it again creates nothing.

// PlanCrmSetup implements Service.PlanCrmSetup.
func (s *service) PlanCrmSetup(ctx context.Context, actor Actor, in PlanCrmSetupInput) (CRMSetupPlan, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CRMSetupPlan{}, err
	}
	email := strings.ToLower(strings.TrimSpace(in.OwnerEmail))
	if email == "" {
		return CRMSetupPlan{}, ErrCRMOwnerUnset
	}
	if !crmEmailShaped(email) {
		return CRMSetupPlan{}, invalid("owner_email", "the deals' owner's email address")
	}
	if err := s.checkCRMConnection(ctx, in); err != nil {
		return CRMSetupPlan{}, err
	}
	if (len(in.Statuses) == 0) != (len(in.Members) == 0) {
		return CRMSetupPlan{}, invalid("statuses", "both reads (statuses and members) or neither")
	}
	conn, err := s.store.GetEnabledCRMConnector(ctx, actor.OrgID)
	switch {
	case errors.Is(err, ErrNotFound):
		return CRMSetupPlan{}, ErrCRMNoSetup
	case err != nil:
		return CRMSetupPlan{}, err
	}
	m, err := ParseCRMMapping(string(conn.Mapping))
	if err != nil || m.Setup == nil {
		return CRMSetupPlan{}, ErrCRMNoSetup
	}
	setup := *m.Setup
	titles := crmSetupTitles(crmStageMapOf(m))
	plan := CRMSetupPlan{ConnectorID: conn.ID, Needed: true, StatusesPath: setup.Statuses.Path, MembersPath: setup.Members.Path}
	if len(in.Statuses) == 0 {
		st := crmSetupStateOf(conn.SetupState)
		plan.Needed = st.OwnerMemberID == "" || st.OwnerEmail != email
		for _, t := range titles {
			if st.Stages[t] == "" {
				plan.Needed = true
			}
		}
		return plan, nil
	}
	have, err := crmSetupStatuses(setup.Statuses, in.Statuses)
	if err != nil {
		return CRMSetupPlan{}, err
	}
	owner, err := crmSetupOwner(setup.Members, in.Members, email)
	if err != nil {
		return CRMSetupPlan{}, err
	}
	plan.OwnerMemberID = owner
	now := s.now()
	state := CRMSetupState{OwnerEmail: email, OwnerMemberID: owner, Stages: map[string]string{}, SetupAt: &now}
	for _, title := range titles {
		st, ok := have[crmStageFold(title)]
		switch {
		case ok && st.archived:
			plan.Archived = append(plan.Archived, st.title)
		case ok:
			plan.Present = append(plan.Present, st.title)
			state.Stages[title] = st.id
		default:
			call, err := renderCRMHTTP(*setup.CreateStatus, crmVars{"stage.title": crmClean(title, maxCRMStageLen, false)})
			if err != nil {
				return CRMSetupPlan{}, invalid("mapping_json", "setup.create_status does not render: "+err.Error())
			}
			plan.Create = append(plan.Create, *call)
		}
	}
	if len(plan.Create) > 0 || len(plan.Archived) > 0 {
		return plan, nil
	}
	// What is recorded stays: an answer (which any caller of the tool can
	// hand over, not only the workflow's own read) never replaces the
	// recorded owner of the same owner_email, or a recorded stage's id. A
	// new owner_email (the workflow's input, a person's) records anew.
	prev := crmSetupStateOf(conn.SetupState)
	if prev.OwnerMemberID != "" && prev.OwnerEmail == email {
		state.OwnerMemberID, plan.OwnerMemberID = prev.OwnerMemberID, prev.OwnerMemberID
	}
	for title, id := range prev.Stages {
		if _, ok := state.Stages[title]; ok && id != "" {
			state.Stages[title] = id
		}
	}
	body, err := json.Marshal(state)
	if err != nil {
		return CRMSetupPlan{}, fmt.Errorf("crm setup state: %w", err)
	}
	if err := s.store.SetCRMConnectorSetupState(ctx, actor.OrgID, conn.ID, body); err != nil {
		return CRMSetupPlan{}, s.notFound(ctx, err, "crm connector", conn.ID)
	}
	plan.Recorded = true
	return plan, nil
}

func crmStageMapOf(m CRMMapping) map[string]string {
	if m.DealStage == nil {
		return nil
	}
	return m.DealStage.StageMap
}

// crmSetupTitles are the stage map's set values, trimmed, deduplicated
// (case-insensitively) and in crmStageKeys order.
func crmSetupTitles(stageMap map[string]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range crmStageKeys {
		v := strings.TrimSpace(stageMap[k])
		if crmStageUnsetValue(v) || seen[crmStageFold(v)] {
			continue
		}
		seen[crmStageFold(v)] = true
		out = append(out, v)
	}
	return out
}

// crmStageFold is a stage title as compared: trimmed, case-folded. The
// CRM refuses a second status of the same title.
func crmStageFold(title string) string { return strings.ToLower(strings.TrimSpace(title)) }

type crmSetupStatus struct {
	id, title string
	archived  bool
}

// crmSetupStatuses reads the statuses read's answer: the statuses by
// folded title; a live one of a title wins over an archived one.
func crmSetupStatuses(l *CRMSetupList, raw json.RawMessage) (map[string]crmSetupStatus, error) {
	v, err := decodeCRMResponse(raw)
	if err != nil {
		return nil, err
	}
	list := crmJSONList(v, l.ListPath)
	if list == nil {
		return nil, invalid("statuses", "the CRM's answer has no list at "+l.ListPath)
	}
	have := make(map[string]crmSetupStatus, len(list))
	for _, item := range list {
		title := crmJSONString(item, l.NamePath)
		if strings.TrimSpace(title) == "" {
			continue
		}
		archived := false
		if l.ArchivedPath != "" {
			at, _ := crmJSONAt(item, l.ArchivedPath)
			archived, _ = at.(bool)
		}
		k := crmStageFold(title)
		if prev, dup := have[k]; dup && !prev.archived {
			continue
		}
		have[k] = crmSetupStatus{id: crmJSONString(item, l.IDPath), title: crmClean(title, maxCRMStageLen, false), archived: archived}
	}
	return have, nil
}

// crmSetupOwner is the id of the active member whose email is email
// (case-insensitively). A member whose access level is one of the list's
// InactiveValues (suspended) owns nothing.
func crmSetupOwner(l *CRMSetupList, raw json.RawMessage, email string) (string, error) {
	v, err := decodeCRMResponse(raw)
	if err != nil {
		return "", err
	}
	list := crmJSONList(v, l.ListPath)
	if list == nil {
		return "", invalid("members", "the CRM's answer has no list at "+l.ListPath)
	}
	for _, item := range list {
		if !strings.EqualFold(strings.TrimSpace(crmJSONString(item, l.NamePath)), email) {
			continue
		}
		inactive := false
		if l.InactivePath != "" {
			level := crmJSONString(item, l.InactivePath)
			for _, iv := range l.InactiveValues {
				inactive = inactive || strings.EqualFold(level, iv)
			}
		}
		if id := crmJSONString(item, l.IDPath); id != "" && !inactive {
			return crmClean(id, maxCRMRefLen, false), nil
		}
	}
	return "", ErrCRMOwnerNotFound
}

// crmEmailShaped reports whether s reads as one email address.
func crmEmailShaped(s string) bool {
	return len(s) >= 3 && len(s) <= 320 && strings.Count(s, "@") == 1 &&
		!strings.HasPrefix(s, "@") && !strings.HasSuffix(s, "@") && !strings.ContainsAny(s, " \t\r\n<>,;\"()[]\\")
}

// crmSetupStateOf reads a connector's setup_state; anything unreadable is
// the zero state (the setup has not run).
func crmSetupStateOf(raw []byte) CRMSetupState {
	var st CRMSetupState
	if len(raw) == 0 || json.Unmarshal(raw, &st) != nil {
		return CRMSetupState{}
	}
	return st
}

// crmSetupStateJSON is setup_state as the connector shows it: "{}" for none.
func crmSetupStateJSON(raw []byte) string {
	if len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

// checkCRMConnection reports, as a finding, a crm_connection the workflow's
// requests could not be sent through: none chosen, not found, not granted
// yet, not allowed by the org's policy, or unusable. It reads only; a
// deployment with no CRMConnections checks nothing beyond the id being set.
func (s *service) checkCRMConnection(ctx context.Context, in PlanCrmSetupInput) error {
	if in.CRMConnection == nil {
		return nil
	}
	id := strings.TrimSpace(*in.CRMConnection)
	if id == "" {
		return ErrCRMConnectionUnset
	}
	if s.crmConnections == nil {
		return nil
	}
	if in.RunID == "" {
		return invalid("run", "the run the connection is checked for")
	}
	return s.crmConnections.Usable(ctx, in.RunID, id)
}
