package trigger

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

const (
	// defaultMatchSample is how many recent events a preview judges unless
	// asked for another number; maxMatchSample bounds it.
	defaultMatchSample = 50
	maxMatchSample     = 200
)

// MatchPreviews judges a source's events against a trigger with the live
// intake's own code, recording nothing. *triggers.Intake satisfies it.
type MatchPreviews interface {
	PreviewPolled(ctx context.Context, trigger *core.Trigger, conn *core.Connection, items []triggers.PollItem) ([]triggers.PolledVerdict, error)
}

// RecentEventsSource reads an integration's newest events as a person:
// through connectionID, which must be userID's own, at most limit of the
// types cfg's events select, oldest first. An integration whose source keeps
// no readable history is triggers.ErrRecentEventsUnsupported. internal/app
// builds it over the poller registry and the caller's credential.
type RecentEventsSource interface {
	RecentEvents(ctx context.Context, userID, connectionID string, cfg core.IntegrationConfig, limit int) (*triggers.RecentEventsResult, error)
}

// PreviewTriggerMatches judges an integration trigger, stored or being
// edited, against the newest events its source keeps (see the rpc's proto
// comment). The judgement is triggers.Intake.PreviewPolled: the poll's
// routing and Accept's decision, never a second implementation of either.
func (s *Service) PreviewTriggerMatches(
	ctx context.Context,
	req *connect.Request[reliantv1.PreviewTriggerMatchesRequest],
) (*connect.Response[reliantv1.PreviewTriggerMatchesResponse], error) {
	userID := auth.MustGetUserID(ctx)
	msg := req.Msg
	trigger, stored, err := s.matchPreviewTrigger(ctx, userID, msg)
	if err != nil {
		return nil, err
	}
	cfg, err := triggers.IntegrationConfigFor(trigger)
	if err != nil {
		return nil, svcerr.InvalidArgument("only an app event trigger can be previewed against recent events")
	}
	out := &reliantv1.PreviewTriggerMatchesResponse{FilterProblems: filterProblems(cfg, trigger.Filter)}

	if s.deps.RecentEvents == nil || s.deps.Matches == nil {
		out.Unavailable = "Previewing against recent events is not available on this server."
		return connect.NewResponse(out), nil
	}
	conn, unavailable, err := s.matchPreviewConnection(ctx, userID, msg.GetConnectionId(), trigger, cfg.Integration)
	if err != nil {
		return nil, err
	}
	if unavailable != "" {
		out.Unavailable = unavailable
		return connect.NewResponse(out), nil
	}
	trigger.ConnectionID = &conn.ID

	sample := int(msg.GetSampleSize())
	if sample <= 0 {
		sample = defaultMatchSample
	}
	sample = min(sample, maxMatchSample)
	recent, err := s.deps.RecentEvents.RecentEvents(ctx, userID, conn.ID, cfg, sample)
	if err != nil {
		out.Unavailable = recentEventsUnavailable(ctx, conn, err)
		return connect.NewResponse(out), nil
	}
	verdicts, err := s.deps.Matches.PreviewPolled(ctx, trigger, conn, recent.Items)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("could not judge the recent events"))
	}
	var recorded map[string]*reliantv1.TriggerEvent
	if stored != nil {
		recorded = s.recordedFor(ctx, userID, stored.ID, verdicts)
	}

	out.Complete, out.Note = recent.Complete, recent.Note
	out.Events = make([]*reliantv1.TriggerMatch, 0, len(verdicts))
	// Newest first: the items came oldest first.
	for _, v := range slices.Backward(verdicts) {
		m := matchToProto(v)
		if m.GetOutcome() == reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_LAUNCHED {
			out.Matched++
		}
		if r, ok := recorded[v.Item.ID]; ok {
			m.Recorded = r
		}
		out.Events = append(out.Events, m)
	}
	return connect.NewResponse(out), nil
}

// matchPreviewTrigger is the trigger a preview judges, and the stored one
// when the request names it (nil for a definition being written). A stored
// inline trigger with a source in the request is that edit, unsaved: its own
// row with the request's source and filter. An activation's source is its
// declaration's, so it is previewed as stored.
func (s *Service) matchPreviewTrigger(ctx context.Context, userID string, msg *reliantv1.PreviewTriggerMatchesRequest) (*core.Trigger, *core.Trigger, error) {
	if id := msg.GetTriggerId(); id != "" {
		stored, err := s.ownedTrigger(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if msg.GetSource() == nil {
			copied := *stored
			return &copied, stored, nil
		}
		if stored.WorkflowTrigger != nil {
			return nil, nil, svcerr.InvalidArgument("an activation's source is its workflow's declaration: preview it without a source")
		}
		edited := *stored
		if err := applyPreviewSource(&edited, msg); err != nil {
			return nil, nil, err
		}
		return &edited, stored, nil
	}
	if msg.GetSource() == nil {
		return nil, nil, svcerr.InvalidArgument("source is required without trigger_id")
	}
	if p := msg.GetProjectId(); p != "" {
		if _, err := s.deps.Projects.GetProjectWithUserCheck(ctx, p, userID); err != nil {
			return nil, nil, triggerDBError("get project", err)
		}
	}
	draft := &core.Trigger{
		// Not stored: an id no event row can carry, so trigger.trigger_id
		// reads as something rather than nothing.
		ID:             "preview",
		UserID:         userID,
		ProjectID:      msg.GetProjectId(),
		Name:           "preview",
		Enabled:        true,
		ActingIdentity: core.ActingIdentityOwner,
	}
	if err := applyPreviewSource(draft, msg); err != nil {
		return nil, nil, err
	}
	return draft, nil, nil
}

// applyPreviewSource sets t's source and filter from the request, read by the
// same conversion CreateTrigger stores a definition's source with.
func applyPreviewSource(t *core.Trigger, msg *reliantv1.PreviewTriggerMatchesRequest) error {
	src, err := triggers.SourceFromDefinition(&reliantv1.TriggerDefinition{
		Source: &reliantv1.TriggerDefinition_Integration{Integration: msg.GetSource()},
	})
	if err != nil {
		var cfgErr *triggers.ConfigError
		if errors.As(err, &cfgErr) {
			return svcerr.InvalidArgument(cfgErr.Error())
		}
		return svcerr.WrapOr(err, svcerr.Internal("could not read the trigger's source"))
	}
	if src.Kind != core.TriggerKindIntegration {
		return svcerr.InvalidArgument("only an app event trigger can be previewed against recent events")
	}
	t.Kind, t.Config, t.Filter = src.Kind, src.Config, strings.TrimSpace(msg.GetFilter())
	return nil
}

// matchPreviewConnection is the caller's own connection the events are read
// through: the one named, else the trigger's, else the caller's default for
// the integration. A preview that has none is not an error but an answer
// (unavailable), so the dialog can say "connect it first".
func (s *Service) matchPreviewConnection(ctx context.Context, userID, requested string, t *core.Trigger, integration string) (*core.Connection, string, error) {
	if requested == "" && t.ConnectionID != nil {
		requested = *t.ConnectionID
	}
	var (
		conn *core.Connection
		err  error
	)
	if requested != "" {
		conn, err = s.deps.Repo.GetConnection(ctx, userID, requested)
	} else {
		conn, err = s.deps.Repo.DefaultConnection(ctx, userID, integration)
	}
	if err != nil && !svcerr.IsNotFound(err) {
		return nil, "", svcerr.WrapOr(err, svcerr.Internal("failed to get connection"))
	}
	name := integrationDisplayName(integration)
	if err != nil || conn == nil || !authz.CanAccessPersonal(ctx, userID, conn.UserID) || conn.IntegrationID != integration ||
		conn.Status == core.ConnectionStatusRevoked {
		return nil, fmt.Sprintf("Connect %s to preview this trigger against its recent events.", name), nil
	}
	if conn.Status == core.ConnectionStatusNeedsReauth {
		return nil, fmt.Sprintf("Reconnect %s (connection %q) to preview this trigger against its recent events.", name, conn.Name), nil
	}
	return conn, "", nil
}

// recentEventsUnavailable words a failed read of the recent events for the
// person: a refused credential is theirs to fix, an unsupported source is a
// fact, anything else is logged and reported briefly.
func recentEventsUnavailable(ctx context.Context, conn *core.Connection, err error) string {
	var ce *httpaction.CredentialError
	switch {
	case errors.Is(err, triggers.ErrRecentEventsUnsupported):
		return err.Error()
	case errors.As(err, &ce) && ce.Code == httpaction.CodeNeedsReauth:
		return fmt.Sprintf("%s Reconnect %q to preview.", strings.TrimSuffix(ce.Message, "."), conn.Name)
	}
	logging.WarnContext(ctx, "could not read an integration's recent events for a match preview",
		"integration", conn.IntegrationID, "connection_id", conn.ID, "error", err)
	return "The recent events could not be read just now; try again in a moment."
}

// recordedFor is what the stored trigger recorded for each judged event,
// keyed by the event's id at its source: by the dedupe key a poll records it
// under, or by its delivery id. A failed read leaves the join out; the
// preview still stands.
func (s *Service) recordedFor(ctx context.Context, userID, triggerID string, verdicts []triggers.PolledVerdict) map[string]*reliantv1.TriggerEvent {
	if len(verdicts) == 0 {
		return nil
	}
	keys := make([]string, 0, len(verdicts))
	ids := make([]string, 0, len(verdicts))
	byKey := make(map[string]string, len(verdicts))
	since := verdicts[0].Item.OccurredAt
	for _, v := range verdicts {
		ids = append(ids, v.Item.ID)
		for _, key := range store.TriggerEventKeys(core.TriggerEventKindIntegration, triggerID+":"+v.Item.ID) {
			keys = append(keys, key)
			byKey[key] = v.Item.ID
		}
		if v.Item.OccurredAt.Before(since) {
			since = v.Item.OccurredAt
		}
	}
	rows, err := s.deps.FiringReads.ListTriggerEventsByDelivery(ctx, userID, triggerID, keys, ids, since.Add(-time.Minute))
	if err != nil {
		logging.WarnContext(ctx, "could not read a trigger's firings for its match preview", "trigger_id", triggerID, "error", err)
		return nil
	}
	out := make(map[string]*reliantv1.TriggerEvent, len(rows))
	for _, row := range rows {
		id, ok := byKey[row.Event.DedupeKey]
		if !ok {
			id, _ = row.Event.Payload["delivery_id"].(string)
		}
		if id == "" {
			continue
		}
		if _, seen := out[id]; seen {
			continue
		}
		ev, err := triggers.EventWithRunToProto(row)
		if err != nil {
			continue
		}
		out[id] = ev
	}
	return out
}

func matchToProto(v triggers.PolledVerdict) *reliantv1.TriggerMatch {
	m := &reliantv1.TriggerMatch{
		DeliveryId: v.Item.ID,
		Event:      v.Item.Type,
		Attributes: v.Item.Attributes,
		Stage:      matchStageToProto(v.Stage),
		Reason:     v.Reason,
	}
	if !v.Item.OccurredAt.IsZero() {
		m.OccurredAt = v.Item.OccurredAt.UTC().Format(time.RFC3339)
	}
	switch v.Outcome {
	case core.TriggerEventPending:
		m.Outcome = reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_LAUNCHED
	case core.TriggerEventSkipped:
		m.Outcome = reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_SKIPPED
	case core.TriggerEventFailed:
		m.Outcome = reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_FAILED
	}
	if v.Payload != nil {
		if payload, err := structpb.NewStruct(v.Payload); err == nil {
			m.Payload = payload
		}
	}
	return m
}

func matchStageToProto(stage triggers.MatchStage) reliantv1.TriggerMatchStage {
	switch stage {
	case triggers.MatchStageType:
		return reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_TYPE
	case triggers.MatchStageMatch:
		return reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_MATCH
	case triggers.MatchStageScope:
		return reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_SCOPE
	case triggers.MatchStageSender:
		return reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_SENDER
	case triggers.MatchStageDefinition:
		return reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_DEFINITION
	case triggers.MatchStageSetup:
		return reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_SETUP
	case triggers.MatchStageOrigin:
		return reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_ORIGIN
	case triggers.MatchStageFilter:
		return reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_FILTER
	}
	return reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_UNSPECIFIED
}

// filterProblems type-checks a trigger's filter against the payload its
// source's events declare, as workflow validation checks a declared
// trigger's: a filter that does not compile, or reads a field none of the
// events declare. Empty for an empty filter, or an integration that declares
// no payload.
func filterProblems(cfg core.IntegrationConfig, filter string) []string {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return nil
	}
	if _, err := triggers.CompileFilter(filter); err != nil {
		return []string{strings.TrimPrefix(err.Error(), "filter: ")}
	}
	schemas := integrationPayloadSchemas(cfg)
	if len(schemas) == 0 {
		return nil
	}
	shape, err := triggerspec.NewShape(nil, schemas...)
	if err != nil {
		return nil
	}
	var out []string
	for _, te := range shape.CheckFilter(filter) {
		msg := te.Reason
		if te.Suggestion != "" {
			msg += " (" + te.Suggestion + ")"
		}
		out = append(out, msg)
	}
	return out
}

// integrationPayloadSchemas is the trigger.payload schema of each of the
// integration's trigger types whose events cfg's events select.
func integrationPayloadSchemas(cfg core.IntegrationConfig) []map[string]any {
	for _, m := range catalog.MustBuiltin().Manifests() {
		if m.GetId() != cfg.Integration {
			continue
		}
		var out []map[string]any
		for _, ts := range m.GetTriggers() {
			if slices.ContainsFunc(ts.GetEvents(), func(ev string) bool {
				return slices.ContainsFunc(cfg.Events, func(p string) bool { return triggers.EventPatternMatches(p, ev) })
			}) {
				out = append(out, manifest.TriggerPayloadSchema(m, ts))
			}
		}
		return out
	}
	return nil
}

// integrationDisplayName is the catalog's name for an integration ("Reliant
// Cloud"), its id when the catalog has none.
func integrationDisplayName(integration string) string {
	for _, m := range catalog.MustBuiltin().Manifests() {
		if m.GetId() == integration && m.GetDisplayName() != "" {
			return m.GetDisplayName()
		}
	}
	return integration
}
