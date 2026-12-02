// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/store"
)

// The deal stage over HTTP (CRMDealHTTP): the CRM sync workflow reads the
// person's deals (the row's rendered read call), hands the CRM's answer to
// ResolveCrmStage, and makes the write it returns, if any. GTM decides, so
// the rule lives in one place and no workflow step chooses a write:
//
//   - their open deal (a stage not in closed_stages, the newest the read
//     returned first) is at the row's stage already: DONE, nothing written;
//   - it is at the stage GTM set last (stage.crm_from, the from-status's):
//     update it to the row's stage;
//   - it is at any other stage: a person set it in the CRM, and it is left
//     alone (SKIPPED, saying which);
//   - they have no open deal: create one at the row's stage, owned by the
//     setup's owner, with the person (and their company) on it; unless
//     their newest deal is won (won_stages: a sale is not reopened), or the
//     row's stage is itself closed (a NOT_A_FIT with no deal to close),
//     both SKIPPED.
//
// An answer GTM cannot read (missing, not JSON, no list at list_path) is a
// FAILED attempt, so the attempt cap, the dependents and a retry apply.

// ResolveCrmStage implements Service.ResolveCrmStage.
func (s *service) ResolveCrmStage(ctx context.Context, actor Actor, in ResolveCrmStageInput) (CRMStageResolution, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CRMStageResolution{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkLen("error", in.Error, 0, maxCRMErrorLen)); err != nil {
		return CRMStageResolution{}, err
	}
	row, err := s.store.GetCRMOutbox(ctx, actor.OrgID, in.ID)
	if err != nil {
		return CRMStageResolution{}, s.notFound(ctx, err, "crm outbox row", in.ID)
	}
	if CRMOutboxKind(row.Kind) != CRMStageChange || CRMOutboxStatus(row.Status) != CRMPending {
		return CRMStageResolution{}, ErrCRMNotHTTPStage
	}
	settle := func(status CRMOutboxStatus, ref, reason string) (CRMStageResolution, error) {
		res, err := s.AckCrmSync(ctx, actor, AckCrmSyncInput{ID: row.ID, Status: status, CRMRef: ref, Error: reason})
		if err != nil {
			return CRMStageResolution{}, err
		}
		return CRMStageResolution{Row: res.Row, Settled: res.Row.Status != CRMPending, Reason: reason}, nil
	}
	if strings.TrimSpace(in.Error) != "" {
		return settle(CRMFailed, "", "reading the person's deals failed: "+in.Error)
	}
	rc, err := s.crmRenderContextOf(ctx, actor.OrgID)
	if err != nil {
		return CRMStageResolution{}, err
	}
	if rc == nil || rc.mapping.DealStage == nil || rc.mapping.DealStage.HTTP == nil {
		return CRMStageResolution{}, ErrCRMNotHTTPStage
	}
	d := rc.mapping.DealStage.HTTP
	varsList, err := s.crmRowsVars(ctx, actor.OrgID, rc, []*store.GtmCrmOutbox{row})
	if err != nil {
		return CRMStageResolution{}, err
	}
	if varsList[0] == nil {
		return settle(CRMSkipped, "", "the row's payload does not read")
	}
	vars, stage, from, ok := crmDealVars(rc.mapping, varsList[0])
	if !ok {
		return settle(CRMSkipped, "", "the CRM connector maps no CRM stage for this row's status (deal_stage.stage_map)")
	}
	// An answer GTM cannot read is a failed attempt, never a refusal: the
	// row's attempts count, and the cap, the dependents and a retry apply.
	resp, err := decodeCRMResponse(in.Response)
	if err != nil {
		return settle(CRMFailed, "", "the CRM's answer to the deals read is missing or does not read as JSON")
	}
	deals, listed := crmJSONAt(resp, d.ListPath)
	list, isList := deals.([]any)
	if !listed || !isList {
		return settle(CRMFailed, "", "the CRM's answer has no list of deals at "+d.ListPath)
	}
	won := map[string]bool{}
	for _, w := range d.WonStages {
		won[crmStageFold(w)] = true
	}
	newestStage := ""
	if len(list) > 0 {
		newestStage = crmClean(crmJSONString(list[0], d.StagePath), maxCRMStageLen, false)
	}
	closed := map[string]bool{}
	for _, c := range d.ClosedStages {
		closed[crmStageFold(c)] = true
	}
	var dealID, dealStage string
	for _, it := range list {
		st := crmJSONString(it, d.StagePath)
		if id := crmJSONString(it, d.IDPath); id != "" && !closed[crmStageFold(st)] {
			dealID, dealStage = crmClean(id, maxCRMRefLen, false), crmClean(st, maxCRMStageLen, false)
			break
		}
	}
	write := func(h *CRMHTTPMapping) (CRMStageResolution, error) {
		call, err := renderCRMHTTP(*h, vars)
		if err != nil {
			return settle(CRMSkipped, "", "the deal's write does not render: "+err.Error())
		}
		return CRMStageResolution{Row: crmOutboxFromRow(row), Call: call}, nil
	}
	switch {
	case dealID != "" && crmStageFold(dealStage) == crmStageFold(stage):
		return settle(CRMDone, dealID, "")
	case dealID != "" && from != "" && crmStageFold(dealStage) == crmStageFold(from):
		vars["deal.id"] = dealID
		return write(d.Update)
	case dealID != "":
		// Not the stage this row's campaign moved the deal to last: set in
		// the CRM by a person, or by another campaign's move of the
		// person. Either way it is not this row's to change.
		set := "this campaign set no stage before"
		if from != "" {
			set = "this campaign last set " + strconvQuote(from)
		}
		return settle(CRMSkipped, "", fmt.Sprintf("the deal is at %s, not a stage this campaign set (%s): it was set in the CRM by a person, or by another campaign's move; GTM leaves it (it would have set %s)",
			strconvQuote(dealStage), set, strconvQuote(stage)))
	case won[crmStageFold(newestStage)]:
		// The person's newest deal is won: a sale, not a lead to reopen.
		return settle(CRMSkipped, "", fmt.Sprintf("the person's newest deal is won (%s); GTM opens no new deal after a won one", strconvQuote(newestStage)))
	case closed[crmStageFold(stage)]:
		return settle(CRMSkipped, "", fmt.Sprintf("the person has no open deal to move to %s", strconvQuote(stage)))
	default:
		return write(d.Create)
	}
}

// crmRefFromResponse is the record id an HTTP connector's call returned:
// read at the row's verb's id_path (a deal stage's create or update), and
// the path it read (the first, when none held one). ref "" when the
// mapping names no id_path or the answer has none there; missing is the
// reason, for a FAILED attempt, when the answer is missing, does not read
// or has none. http reports whether the enabled connector maps the row's
// verb as an HTTP request (its acknowledgement is the workflow's, with the
// answer).
func (s *service) crmRefFromResponse(ctx context.Context, orgID string, row *store.GtmCrmOutbox, raw json.RawMessage) (ref, missing string, http bool, err error) {
	rc, err := s.crmRenderContextOf(ctx, orgID)
	if err != nil || rc == nil {
		return "", "no CRM connector is enabled to read the CRM's answer with", false, err
	}
	var paths []string
	if CRMOutboxKind(row.Kind) == CRMStageChange {
		if d := rc.mapping.DealStage; d != nil && d.HTTP != nil {
			http = true
			paths = append(paths, d.HTTP.Create.IDPath, d.HTTP.Update.IDPath)
		}
	} else if v := rc.mapping.verb(crmVerbOf(CRMOutboxKind(row.Kind))); v != nil && v.HTTP != nil {
		http = true
		paths = append(paths, v.HTTP.IDPath)
	}
	if t := bytes.TrimSpace(raw); len(t) == 0 || string(t) == "null" {
		// http/request@1 hands over a 2xx with an empty body (or, read
		// as auto, one that is not JSON) as null.
		return "", "the CRM's answer is missing: the request succeeded with no JSON body", http, nil
	}
	resp, err := decodeCRMResponse(raw)
	if err != nil {
		return "", "the CRM's answer does not read as JSON", http, nil
	}
	missing = "the connector maps no id_path for this row's verb"
	for _, p := range paths {
		if p == "" {
			continue
		}
		if ref := crmJSONString(resp, p); ref != "" {
			return crmClean(ref, maxCRMRefLen, false), "", http, nil
		}
		if missing == "the connector maps no id_path for this row's verb" {
			missing = "the CRM's answer has no record id at " + p
		}
	}
	return "", missing, http, nil
}
