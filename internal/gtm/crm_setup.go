// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// A CRM connector's setup (CRMSetup, the mapping's setup block): what the
// sync's deal stage rows need the CRM to have before they can be synced.
// The stage map's stages exist on the deals' status attribute, and the
// deals' owner is a member GTM knows the CRM's id of.
//
// It runs in an agent's run, attended (setup_gtm_crm_connector), through
// CRMActions: catalog actions of the setup's integration, authenticated by
// the run owner's own saved connection for it (connauth's run path). The
// key never passes through GTM. It only ever adds: a stage the CRM has,
// archived or not, is never recreated, renamed or reordered, and nothing
// is deleted, so running it again creates nothing.

// ErrCRMOwnerNotFound is a setup whose owner_email is no active member of
// the CRM workspace (FailedPrecondition).
var ErrCRMOwnerNotFound = svcerr.FailedPrecondition("the CRM workspace has no active member with the setup's owner_email; a person invites them in the CRM, or changes owner_email in the connector's setup")

// SetupCrmConnector implements Service.SetupCrmConnector.
func (s *service) SetupCrmConnector(ctx context.Context, actor Actor, run EmailRun, in SetupCrmConnectorInput) (CRMSetupResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CRMSetupResult{}, err
	}
	if in.ConnectorID != "" {
		if err := checkID("connector_id", in.ConnectorID); err != nil {
			return CRMSetupResult{}, err
		}
	}
	if s.crmActions == nil {
		return CRMSetupResult{}, ErrCRMSetupUnavailable
	}
	if err := s.ensureCRMConnectors(ctx, actor.OrgID); err != nil {
		return CRMSetupResult{}, err
	}
	conn, setup, stageMap, err := s.crmSetupConnector(ctx, actor.OrgID, in.ConnectorID)
	if err != nil {
		return CRMSetupResult{}, err
	}
	call := func(action string, params map[string]any) (map[string]any, error) {
		return s.crmActions.RunAction(ctx, actor, run, setup.uses(action), params)
	}
	attr := map[string]any{"target": setup.Target, "identifier": setup.Identifier, "attribute": setup.Attribute}

	// Read everything first: an owner the CRM lacks fails before any write.
	statuses, err := call(crmSetupListStatuses, attr)
	if err != nil {
		return CRMSetupResult{}, err
	}
	have, err := crmSetupStatuses(statuses)
	if err != nil {
		return CRMSetupResult{}, err
	}
	members, err := call(crmSetupListMembers, map[string]any{})
	if err != nil {
		return CRMSetupResult{}, err
	}
	owner, err := crmSetupOwner(members, setup.OwnerEmail)
	if err != nil {
		return CRMSetupResult{}, err
	}

	out := CRMSetupResult{OwnerEmail: setup.OwnerEmail, OwnerMemberID: owner}
	now := s.now()
	state := CRMSetupState{OwnerEmail: setup.OwnerEmail, OwnerMemberID: owner, Stages: map[string]string{}, SetupAt: &now}
	for _, title := range crmSetupTitles(stageMap) {
		if st, ok := have[crmStageFold(title)]; ok {
			if st.archived {
				out.Archived = append(out.Archived, st.title)
				continue
			}
			out.Present = append(out.Present, st.title)
			state.Stages[title] = st.id
			continue
		}
		params := map[string]any{"title": title}
		for k, v := range attr {
			params[k] = v
		}
		created, err := call(crmSetupCreateStatus, params)
		if err != nil {
			// What was created so far stays, and a rerun finds it.
			return CRMSetupResult{}, err
		}
		id, _ := created["id"].(string)
		out.Created = append(out.Created, title)
		state.Stages[title] = id
	}
	body, err := json.Marshal(state)
	if err != nil {
		return CRMSetupResult{}, fmt.Errorf("crm setup state: %w", err)
	}
	if err := s.store.SetCRMConnectorSetupState(ctx, actor.OrgID, conn, body); err != nil {
		return CRMSetupResult{}, s.notFound(ctx, err, "crm connector", conn)
	}
	stored, err := s.store.GetCRMConnector(ctx, actor.OrgID, conn)
	if err != nil {
		return CRMSetupResult{}, s.notFound(ctx, err, "crm connector", conn)
	}
	out.Connector = crmConnectorFromRow(stored)
	return out, nil
}

// crmSetupConnector is the connector a setup runs for (id, or "" for the
// enabled connector when it has a setup, else the org's one connector with
// one), its setup and its stage map.
func (s *service) crmSetupConnector(ctx context.Context, orgID, id string) (string, CRMSetup, map[string]string, error) {
	parse := func(raw []byte) (CRMMapping, error) {
		m, err := ParseCRMMapping(string(raw))
		if err != nil {
			return m, svcerr.WithCause(svcerr.FailedPrecondition("the CRM connector's mapping does not parse; a person fixes it in GTM settings"), err)
		}
		return m, nil
	}
	if id != "" {
		row, err := s.store.GetCRMConnector(ctx, orgID, id)
		if err != nil {
			return "", CRMSetup{}, nil, s.notFound(ctx, err, "crm connector", id)
		}
		m, err := parse(row.Mapping)
		if err != nil {
			return "", CRMSetup{}, nil, err
		}
		if m.Setup == nil {
			return "", CRMSetup{}, nil, ErrCRMNoSetup
		}
		return row.ID, *m.Setup, crmStageMapOf(m), nil
	}
	rows, err := s.store.ListCRMConnectors(ctx, orgID)
	if err != nil {
		return "", CRMSetup{}, nil, err
	}
	var withSetup []string
	found := map[string]CRMMapping{}
	for _, r := range rows {
		m, err := ParseCRMMapping(string(r.Mapping))
		if err != nil || m.Setup == nil {
			continue
		}
		if r.Enabled {
			return r.ID, *m.Setup, crmStageMapOf(m), nil
		}
		withSetup = append(withSetup, r.ID)
		found[r.ID] = m
	}
	if len(withSetup) != 1 {
		return "", CRMSetup{}, nil, invalid("connector_id", "name the CRM connector to set up: the org has no enabled connector with a setup block, and not exactly one with one")
	}
	m := found[withSetup[0]]
	return withSetup[0], *m.Setup, crmStageMapOf(m), nil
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

// crmSetupStatuses reads status.list's output: the statuses by folded title.
func crmSetupStatuses(out map[string]any) (map[string]crmSetupStatus, error) {
	list, ok := out["statuses"].([]any)
	if !ok {
		return nil, errors.New("crm setup: status.list returned no statuses list")
	}
	have := make(map[string]crmSetupStatus, len(list))
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		title, _ := m["title"].(string)
		if strings.TrimSpace(title) == "" {
			continue
		}
		id, _ := m["id"].(string)
		archived, _ := m["archived"].(bool)
		k := crmStageFold(title)
		if prev, dup := have[k]; dup && !prev.archived {
			// A live one of the title wins over an archived one.
			continue
		}
		have[k] = crmSetupStatus{id: id, title: title, archived: archived}
	}
	return have, nil
}

// crmSetupOwner is the member id of the active member whose email is
// email (case-insensitively). A suspended member owns nothing.
func crmSetupOwner(out map[string]any, email string) (string, error) {
	list, ok := out["members"].([]any)
	if !ok {
		return "", errors.New("crm setup: workspace_member.list returned no members list")
	}
	want := strings.ToLower(strings.TrimSpace(email))
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		addr, _ := m["email"].(string)
		level, _ := m["access_level"].(string)
		id, _ := m["id"].(string)
		if strings.ToLower(strings.TrimSpace(addr)) == want && !strings.EqualFold(level, "suspended") && id != "" {
			return id, nil
		}
	}
	return "", ErrCRMOwnerNotFound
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
