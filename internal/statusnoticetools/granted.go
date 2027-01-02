// Copyright (c) 2025 Reliant Labs
package statusnoticetools

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	statusv1 "github.com/reliant-labs/reliant/gen/controlplane/services/status/v1"
	statusv1connect "github.com/reliant-labs/reliant/gen/controlplane/services/status/v1/controlplanev1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// featureStatusNoticePermission is what GetStatusPage.server_features names
// when the control plane takes an agent's notice from this server. Nothing is
// asked of one that doesn't: it could keep the chat and run of a call where
// deleting an account does not clear them.
const featureStatusNoticePermission = "status_notice_permission"

// publishingRPC is every StatusService rpc that changes what a status page
// shows. Only sendGranted calls it.
type publishingRPC interface {
	PublishStatusUpdate(context.Context, *connect.Request[statusv1.PublishStatusUpdateRequest]) (*connect.Response[statusv1.PublishStatusUpdateResponse], error)
	HideStatusUpdate(context.Context, *connect.Request[statusv1.HideStatusUpdateRequest]) (*connect.Response[statusv1.HideStatusUpdateResponse], error)
	CancelMaintenance(context.Context, *connect.Request[statusv1.CancelMaintenanceRequest]) (*connect.Response[statusv1.CancelMaintenanceResponse], error)
	UpdateMaintenance(context.Context, *connect.Request[statusv1.UpdateMaintenanceRequest]) (*connect.Response[statusv1.UpdateMaintenanceResponse], error)
}

var noticeActions = map[string]statusv1.StatusNoticeAction{
	"publish": statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_PUBLISH_UPDATE,
	"hide":    statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_HIDE_UPDATE,
	"cancel":  statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_CANCEL_MAINTENANCE,
	"change":  statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_UPDATE_MAINTENANCE,
}

// PreviewStatusNotice is what the card for change shows, as the control plane
// builds it. It writes nothing.
func (c *Controller) PreviewStatusNotice(ctx context.Context, userID, projectID string, change tools.StatusNoticeChange) (tools.StatusNoticePreview, error) {
	var none tools.StatusNoticePreview
	action, ok := noticeActions[change.Action]
	if !ok {
		return none, fmt.Errorf("%q is no notice action", change.Action)
	}
	if c.statementSecret == "" {
		return none, tools.ErrStatusNoticeNotOffered
	}
	jwt, err := c.asUserSession(ctx, userID)
	if err != nil {
		return none, err
	}
	envID, envName, err := c.environment(ctx, jwt, projectID, change.Environment)
	if err != nil {
		return none, err
	}
	// environment() found envID among the project's org's environments.
	project, err := c.projects.GetProject(ctx, projectID)
	if err != nil || project == nil || project.OrgID == nil {
		return none, fmt.Errorf("could not read the calling chat's project: %w", cmp.Or(err, errors.New("it has no org")))
	}
	page, err := c.status.GetStatusPage(ctx, asAgentFor(jwt, &statusv1.GetStatusPageRequest{EnvironmentId: envID}))
	if err != nil {
		return none, refusal(err)
	}
	if !slices.Contains(page.Msg.GetServerFeatures(), featureStatusNoticePermission) {
		return none, tools.ErrStatusNoticeNotOffered
	}

	req := &statusv1.GrantStatusNoticeRequest{
		IncidentId: change.IncidentID, MaintenanceId: change.MaintenanceID, ExpectedRevision: change.ExpectedRevision,
		Action: action, UpdateId: change.UpdateID, HideReason: change.Reason,
	}
	if action == statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_UPDATE_MAINTENANCE {
		req.Change = windowChange(change)
	}
	resp, err := c.status.PreviewStatusNotice(ctx, asAgentFor(jwt, &statusv1.PreviewStatusNoticeRequest{
		IncidentId: req.IncidentId, MaintenanceId: req.MaintenanceId, ExpectedRevision: req.ExpectedRevision,
		Action: req.Action, UpdateId: req.UpdateId, HideReason: req.HideReason, Change: req.Change,
	}))
	if err != nil {
		return none, refusal(err)
	}
	content := resp.Msg.GetContent()
	if content.GetEnvironmentId() != envID {
		return none, fmt.Errorf("that notice is not on the status page of %s", change.Environment)
	}
	req.ExpectedRevision, req.Shown = resp.Msg.GetExpectedRevision(), content
	out := tools.StatusNoticePreview{
		OrgID: *project.OrgID, EnvironmentName: cmp.Or(envName, envID),
		Title: content.GetTitle(), Body: content.GetBody(),
		PageURL: content.GetPageUrl(), PagePublic: content.GetPagePublic(),
		HiddenCharacters: resp.Msg.GetHiddenCharacters(),
	}
	if newTitle := content.GetAfter().GetTitle(); newTitle != "" && newTitle != out.Title && len(out.HiddenCharacters) > 0 {
		out.Title = newTitle
	}
	if !resp.Msg.GetGrantable() {
		if len(out.HiddenCharacters) == 0 {
			return none, errors.New("the control plane takes no approval of this notice")
		}
		return out, nil
	}
	// Components come in any order; one order makes one hash.
	sortComponents(content.GetComponents())
	sortComponents(content.GetAfter().GetComponents())
	// The hash is over the message: protojson's output is not stable.
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return none, fmt.Errorf("encoding the notice: %w", err)
	}
	sum := sha256.Sum256(wire)
	out.Hash = "status_notice:" + hex.EncodeToString(sum[:])
	shown, err := protojson.Marshal(req)
	if err != nil {
		return none, fmt.Errorf("encoding the notice for its card: %w", err)
	}
	out.GrantRequestJSON = string(shown)
	return out, nil
}

func sortComponents(in []*statusv1.StatusNoticeComponent) {
	slices.SortFunc(in, func(a, b *statusv1.StatusNoticeComponent) int { return cmp.Compare(a.GetId(), b.GetId()) })
}

// windowChange is the parts of a window change changes.
func windowChange(change tools.StatusNoticeChange) *statusv1.StatusNoticeChange {
	out := &statusv1.StatusNoticeChange{
		EndNow: change.EndNow, ComponentIds: change.ComponentIDs, SilenceAlerts: change.SilenceAlerts,
	}
	if change.Title != "" {
		out.Title = &change.Title
	}
	if !change.StartsAt.IsZero() {
		out.StartsAt = timestamppb.New(change.StartsAt)
	}
	if !change.EndsAt.IsZero() {
		out.EndsAt = timestamppb.New(change.EndsAt)
	}
	return out
}

// ApplyStatusNotice makes the change granted's card showed, as the person who
// granted it.
func (c *Controller) ApplyStatusNotice(ctx context.Context, userID string, granted tools.StatusNoticeGranted) (tools.StatusNotice, error) {
	var none tools.StatusNotice
	var req statusv1.GrantStatusNoticeRequest
	if err := protojson.Unmarshal([]byte(granted.GrantRequestJSON), &req); err != nil {
		return none, fmt.Errorf("reading the approved notice: %w", err)
	}
	jwt, err := c.asUserSession(ctx, userID)
	if err != nil {
		return none, err
	}
	return c.sendGranted(ctx, jwt, auth.StatusNoticeRunClaims{
		OrgID: granted.OrgID, UserID: userID, ChatID: granted.ChatID, RunID: granted.RunID,
	}, granted.GrantID, &req)
}

// sendGranted is the one way this package changes what a status page shows:
// with a person's grant, and the server's statement of the chat and run the
// call comes from, signed for exactly this request. A publish never sends a
// body, so the draft goes out as written.
func (c *Controller) sendGranted(ctx context.Context, jwt string, who auth.StatusNoticeRunClaims, grantID string, req *statusv1.GrantStatusNoticeRequest) (tools.StatusNotice, error) {
	var none tools.StatusNotice
	if grantID == "" {
		return none, errors.New("no grant: nothing is published without one")
	}
	call := auth.StatusNoticeCall{
		IncidentID: req.GetIncidentId(), MaintenanceID: req.GetMaintenanceId(),
		ExpectedRevision: req.GetExpectedRevision(), GrantID: grantID,
	}
	switch req.GetAction() {
	case statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_PUBLISH_UPDATE:
		call.RPC, call.UpdateID = statusv1connect.StatusServicePublishStatusUpdateProcedure, req.GetUpdateId()
		statement, err := c.statement(who, call)
		if err != nil {
			return none, err
		}
		msg := asAgentFor(jwt, &statusv1.PublishStatusUpdateRequest{
			IncidentId: call.IncidentID, MaintenanceId: call.MaintenanceID, ExpectedRevision: call.ExpectedRevision,
			UpdateId: call.UpdateID, GrantId: grantID,
		})
		msg.Header().Set(auth.StatusNoticeRunHeader, statement)
		resp, err := c.publisher.PublishStatusUpdate(ctx, msg)
		if err != nil {
			return none, refusal(err)
		}
		return notice(resp.Msg.GetIncident(), resp.Msg.GetMaintenance()), nil
	case statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_HIDE_UPDATE:
		call.RPC, call.UpdateID, call.Reason = statusv1connect.StatusServiceHideStatusUpdateProcedure, req.GetUpdateId(), req.GetHideReason()
		statement, err := c.statement(who, call)
		if err != nil {
			return none, err
		}
		msg := asAgentFor(jwt, &statusv1.HideStatusUpdateRequest{
			IncidentId: call.IncidentID, MaintenanceId: call.MaintenanceID, ExpectedRevision: call.ExpectedRevision,
			UpdateId: call.UpdateID, Reason: call.Reason, GrantId: grantID,
		})
		msg.Header().Set(auth.StatusNoticeRunHeader, statement)
		resp, err := c.publisher.HideStatusUpdate(ctx, msg)
		if err != nil {
			return none, refusal(err)
		}
		return notice(resp.Msg.GetIncident(), resp.Msg.GetMaintenance()), nil
	case statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_CANCEL_MAINTENANCE:
		call.RPC = statusv1connect.StatusServiceCancelMaintenanceProcedure
		statement, err := c.statement(who, call)
		if err != nil {
			return none, err
		}
		msg := asAgentFor(jwt, &statusv1.CancelMaintenanceRequest{
			MaintenanceId: call.MaintenanceID, ExpectedRevision: call.ExpectedRevision, GrantId: grantID,
		})
		msg.Header().Set(auth.StatusNoticeRunHeader, statement)
		resp, err := c.publisher.CancelMaintenance(ctx, msg)
		if err != nil {
			return none, refusal(err)
		}
		return maintenanceNotice(resp.Msg.GetMaintenance()), nil
	case statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_UPDATE_MAINTENANCE:
		change := req.GetChange()
		m := &statusv1.UpdateMaintenanceRequest{
			MaintenanceId: req.GetMaintenanceId(), ExpectedRevision: req.GetExpectedRevision(), GrantId: grantID,
			StartsAt: change.GetStartsAt(), EndsAt: change.GetEndsAt(), EndNow: change.GetEndNow(),
			ComponentIds: change.GetComponentIds(),
		}
		if change != nil {
			m.Title, m.SilenceAlerts = change.Title, change.SilenceAlerts
		}
		call.RPC = statusv1connect.StatusServiceUpdateMaintenanceProcedure
		call.Title, call.StartsAt, call.EndsAt = m.Title, statementTime(m.StartsAt), statementTime(m.EndsAt)
		call.EndNow, call.ComponentIDs, call.SilenceAlerts = m.EndNow, m.ComponentIds, m.SilenceAlerts
		statement, err := c.statement(who, call)
		if err != nil {
			return none, err
		}
		msg := asAgentFor(jwt, m)
		msg.Header().Set(auth.StatusNoticeRunHeader, statement)
		resp, err := c.publisher.UpdateMaintenance(ctx, msg)
		if err != nil {
			return none, refusal(err)
		}
		return maintenanceNotice(resp.Msg.GetMaintenance()), nil
	}
	return none, fmt.Errorf("%s is no notice action", req.GetAction())
}

// statement is the server's statement for call, minted just before it is sent.
func (c *Controller) statement(who auth.StatusNoticeRunClaims, call auth.StatusNoticeCall) (string, error) {
	return auth.SignStatusNoticeRun(c.statementSecret, who, call, time.Now())
}

// statementTime is t as the statement writes it, nil when unset.
func statementTime(t *timestamppb.Timestamp) *string {
	if t == nil {
		return nil
	}
	s := t.AsTime().UTC().Format(time.RFC3339Nano)
	return &s
}
