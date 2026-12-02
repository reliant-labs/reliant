// Copyright (c) 2026 Reliant Labs

package gtm

import (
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
//     setup's owner, with the person (and their company) on it; unless the
//     row's stage is itself closed (a NOT_A_FIT with no deal to close:
//     SKIPPED).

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
	resp, err := decodeCRMResponse(in.Response)
	if err != nil {
		return CRMStageResolution{}, err
	}
	deals, listed := crmJSONAt(resp, d.ListPath)
	list, isList := deals.([]any)
	if !listed || !isList {
		return CRMStageResolution{}, invalid("response", "the CRM's answer has no list at "+d.ListPath)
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
		return settle(CRMSkipped, "", fmt.Sprintf("a person set the deal's stage to %s in the CRM; GTM leaves it (it would have set %s)", strconvQuote(dealStage), strconvQuote(stage)))
	case closed[crmStageFold(stage)]:
		return settle(CRMSkipped, "", fmt.Sprintf("the person has no open deal to move to %s", strconvQuote(stage)))
	default:
		return write(d.Create)
	}
}

// crmRefFromResponse is the record id an HTTP connector's call returned:
// read at the row's verb's id_path (a deal stage's create or update).
// "" when the mapping names none or the response has none there.
func (s *service) crmRefFromResponse(ctx context.Context, orgID string, row *store.GtmCrmOutbox, raw json.RawMessage) (string, error) {
	rc, err := s.crmRenderContextOf(ctx, orgID)
	if err != nil || rc == nil {
		return "", err
	}
	var paths []string
	if CRMOutboxKind(row.Kind) == CRMStageChange {
		if d := rc.mapping.DealStage; d != nil && d.HTTP != nil {
			paths = append(paths, d.HTTP.Create.IDPath, d.HTTP.Update.IDPath)
		}
	} else if v := rc.mapping.verb(crmVerbOf(CRMOutboxKind(row.Kind))); v != nil && v.HTTP != nil {
		paths = append(paths, v.HTTP.IDPath)
	}
	resp, err := decodeCRMResponse(raw)
	if err != nil {
		return "", err
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if ref := crmJSONString(resp, p); ref != "" {
			return crmClean(ref, maxCRMRefLen, false), nil
		}
	}
	return "", nil
}
