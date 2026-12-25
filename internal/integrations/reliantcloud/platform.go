// Copyright (c) 2025 Reliant Labs

package reliantcloud

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/structpb"

	pev1 "github.com/reliant-labs/reliant/gen/controlplane/services/platform_events/v1"
	"github.com/reliant-labs/reliant/gen/controlplane/services/platform_events/v1/controlplanev1connect"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// The platform-event triggers, polled from ListPlatformEvents: every type
// the vendored controlplane.v1.PlatformEvent declares (one per arm of its
// payload oneof, named by the arm's platform_event_type option), the same
// catalog tools/integrationgen generates the manifest's triggers from.
//
//   - The log is the org's: one cursor per trigger, whatever its projects,
//     beside the vulnerability feed's per-project ones in the same stored
//     cursor (cursorState.E). The org is the connection's: its access token
//     is minted in, and reads, one org.
//   - The control plane pre-filters in SQL on what the trigger declares
//     (platformQuery): its event types, and the project, environment and
//     workload its match names. The filters only ever narrow to a SUPERSET
//     of what the trigger matches; TriggerPoller still routes every item
//     (IntegrationEventMatches), then the intake applies the filter, dedupe
//     and rate limit.
//   - Baseline: the log's head for those filters, no items. A trigger that
//     starts following platform events later (an edit adds a type) is
//     baselined on the poll that first sees it, alone, like a project that
//     joins the vulnerability match.
//   - A cursor the control plane refuses re-baselines and reports the gap.
//   - An item is one event. Its id is "<type>:<dedupe_key or id>", so a
//     best-effort emitter's repeat of one change fires once.
//   - The doorbell (Doorbell) only makes a poll happen sooner; the poll
//     reads the log, so a lost or forged ring costs latency, never an event.

// platformSender is trigger.sender for every platform event: Reliant Cloud,
// attested by the authenticated answer of the pinned origin.
var platformSender = core.TriggerSender{
	Kind: core.TriggerSenderKindWebhook, ID: ID, DisplayName: "Reliant Cloud platform events", Verified: true,
}

// PlatformRoutingAttributes are the payload fields, per payload message
// name, that are attributes too: low-cardinality strings a trigger routes on
// with `match`. Each must be a singular string field of the message;
// tools/integrationgen fails a run that names anything else. The delivery
// sets each one on every event of the message's types, and the generated
// manifest declares it: one table, so the two cannot disagree.
func PlatformRoutingAttributes() map[string][]string {
	return map[string][]string{
		"ReleaseHealthVerdictEvent": {"verdict"},
		"GateRecordedEvent":         {"gate", "result"},
		"PromotionRefusedEvent":     {"reason_code"},
		"DeployFailedEvent":         {"phase"},
		"AlertTransitionEvent":      {"rule", "severity"},
		"IssueTransitionEvent":      {"platform", "service"},
		"TestRunRecordedEvent":      {"lane", "branch"},
	}
}

// platformRouting is PlatformRoutingAttributes, read once.
var platformRouting = PlatformRoutingAttributes()

// PlatformCommonAttributes are the envelope's routing facts, set on every
// platform event ("" when the event has none). tools/integrationgen declares
// exactly these, with their descriptions.
func PlatformCommonAttributes() []string {
	return []string{"project", "environment", "environment_id", "environment_kind", "workload", "release_version"}
}

// PlatformEventTypes is every event type the vendored PlatformEvent's
// payload arms declare, in the proto's order, vulnerability.found aside: it
// is the vulnerability feed's (should the control plane ever log it too, the
// feed stays its one source, so it never fires twice).
func PlatformEventTypes() []string { return slices.Clone(platformTypes()) }

var platformTypes = sync.OnceValue(func() []string {
	ev := (&pev1.PlatformEvent{}).ProtoReflect().Descriptor()
	oneof := ev.Oneofs().ByName("payload")
	var out []string
	for i := 0; i < oneof.Fields().Len(); i++ {
		if t := armType(oneof.Fields().Get(i)); t != "" && t != EventVulnerabilityFound {
			out = append(out, t)
		}
	}
	return out
})

// armType is a payload arm's platform_event_type option, "" when it has none.
func armType(f protoreflect.FieldDescriptor) string {
	opts, ok := f.Options().(*descriptorpb.FieldOptions)
	if !ok || opts == nil || !proto.HasExtension(opts, pev1.E_PlatformEventType) {
		return ""
	}
	t, _ := proto.GetExtension(opts, pev1.E_PlatformEventType).(string)
	return t
}

// isPlatformType reports whether t is one of PlatformEventTypes.
func isPlatformType(t string) bool { return slices.Contains(platformTypes(), t) }

// maxFilterValues is ListPlatformEventsRequest's bound on each repeated
// filter. A trigger that would send more sends none for that field: a
// superset, which the poller's routing narrows.
const maxFilterValues = 64

// platformQuery is the server-side filter of a trigger's platform events.
type platformQuery struct {
	types, projects, environments, workloads []string
}

// PlatformFilters is what a trigger's source asks ListPlatformEvents for:
// the event types its events select (a "*" or more than the request takes
// asks for every type), and the projects, environments (by name or id) and
// workloads its match names, literal or input-scoped. follows is false when
// none of its events is a platform type.
func PlatformFilters(cfg core.IntegrationConfig) (types, projects, environments, workloads []string, follows bool) {
	q, ok := platformQueryFor(cfg)
	return q.types, q.projects, q.environments, q.workloads, ok
}

func platformQueryFor(cfg core.IntegrationConfig) (platformQuery, bool) {
	var (
		q       platformQuery
		follows bool
		all     bool
	)
	for _, pattern := range cfg.Events {
		hit := slices.ContainsFunc(platformTypes(), func(t string) bool { return triggers.EventPatternMatches(pattern, t) })
		if !hit {
			continue
		}
		follows = true
		switch {
		case pattern == "*":
			all = true
		case platformTypePattern(pattern):
			q.types = append(q.types, pattern)
		default:
			// A pattern the request's grammar cannot carry: ask for every
			// type, and let the routing narrow.
			all = true
		}
	}
	if !follows {
		return platformQuery{}, false
	}
	if all {
		q.types = nil
	}
	q.types = boundedSet(q.types)
	q.projects = matchValues(cfg, "project")
	q.environments = matchValues(cfg, "environment", "environment_id")
	q.workloads = matchValues(cfg, "workload")
	return q, true
}

// platformTypePattern reports whether p is a ListPlatformEventsRequest.types
// entry: "<family>.<event>" or "<family>.*".
func platformTypePattern(p string) bool {
	family, event, ok := cutDot(p)
	return ok && lowerIdent(family) && (event == "*" || lowerIdent(event))
}

func cutDot(s string) (string, string, bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			return s[:i], s[i+1:], true
		}
	}
	return "", "", false
}

func lowerIdent(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if (s[i] < 'a' || s[i] > 'z') && s[i] != '_' {
			return false
		}
	}
	return true
}

// matchValues is the values a trigger's match names for any of keys: the
// literal and the input-scoped ones, sorted, without duplicates. nil (no
// filter) when it names none or more than the request takes.
func matchValues(cfg core.IntegrationConfig, keys ...string) []string {
	var out []string
	for _, k := range keys {
		if v := cfg.Match[k]; v != "" {
			out = append(out, v)
		}
		for _, v := range cfg.MatchAny[k] {
			if v != "" {
				out = append(out, v)
			}
		}
	}
	return boundedSet(out)
}

func boundedSet(in []string) []string {
	if len(in) == 0 || len(in) > maxFilterValues {
		return nil
	}
	out := slices.Clone(in)
	sort.Strings(out)
	return slices.Compact(out)
}

func (q platformQuery) request(cursor string, pageSize int32) *pev1.ListPlatformEventsRequest {
	return &pev1.ListPlatformEventsRequest{
		Cursor: cursor, PageSize: pageSize,
		Types: q.types, Projects: q.projects, Environments: q.environments, Workloads: q.workloads,
	}
}

// platformHead is the log's newest position for q.
func (p *poller) platformHead(ctx context.Context, client controlplanev1connect.PlatformEventsServiceClient, q platformQuery) (string, error) {
	resp, err := p.listPlatform(ctx, client, q.request("", 1))
	if err != nil {
		return "", err
	}
	return resp.GetHeadCursor(), nil
}

// platformAfter reads q's events after cursor, following has_more for at
// most maxPagesPerProject pages, and the cursor to resume from.
func (p *poller) platformAfter(ctx context.Context, client controlplanev1connect.PlatformEventsServiceClient, q platformQuery, cursor string) ([]*pev1.PlatformEvent, string, error) {
	var out []*pev1.PlatformEvent
	for range maxPagesPerProject {
		resp, err := p.listPlatform(ctx, client, q.request(cursor, pageSize))
		if err != nil {
			return nil, "", err
		}
		out = append(out, resp.GetEvents()...)
		if resp.GetNextCursor() != "" {
			cursor = resp.GetNextCursor()
		}
		if !resp.GetHasMore() {
			break
		}
	}
	return out, cursor, nil
}

func (p *poller) listPlatform(ctx context.Context, client controlplanev1connect.PlatformEventsServiceClient, req *pev1.ListPlatformEventsRequest) (*pev1.ListPlatformEventsResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := client.ListPlatformEvents(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, classifyPlatform(err)
	}
	return resp.Msg, nil
}

// followPlatform is one poll of the platform log: the items after the stored
// cursor (nil: the trigger's first poll that follows the log, a baseline),
// the cursor to store, and the gap when the control plane refused it.
func (p *poller) followPlatform(ctx context.Context, client controlplanev1connect.PlatformEventsServiceClient, q platformQuery, stored *string) (items []triggers.PollItem, next string, gap string, err error) {
	if stored == nil {
		head, err := p.platformHead(ctx, client, q)
		return nil, head, "", err
	}
	events, at, err := p.platformAfter(ctx, client, q, *stored)
	var ce *connect.Error
	if errors.As(err, &ce) && ce.Code() == connect.CodeInvalidArgument {
		head, herr := p.platformHead(ctx, client, q)
		if herr != nil {
			return nil, "", "", herr
		}
		return nil, head, fmt.Sprintf("Reliant Cloud refused the platform event cursor (%s); its events until now were skipped", ce.Message()), nil
	}
	if err != nil {
		return nil, "", "", err
	}
	return PlatformItems(events), at, "", nil
}

// PlatformItems is one item per event, in the log's order; an event of a
// type this build does not know (a control plane newer than its vendored
// proto) or vulnerability.found (the feed's) is left out.
func PlatformItems(events []*pev1.PlatformEvent) []triggers.PollItem {
	out := make([]triggers.PollItem, 0, len(events))
	for _, e := range events {
		if e.GetId() == "" || !isPlatformType(e.GetType()) {
			continue
		}
		key := e.GetDedupeKey()
		if key == "" {
			key = e.GetId()
		}
		occurred := e.GetOccurredAt()
		if occurred == nil {
			occurred = e.GetRecordedAt()
		}
		s := platformSender
		out = append(out, triggers.PollItem{
			ID:         e.GetType() + ":" + key,
			Type:       e.GetType(),
			OccurredAt: occurred.AsTime().UTC(),
			Attributes: PlatformAttributes(e),
			Data:       PlatformData(e),
			Sender:     &s,
		})
	}
	return out
}

// PlatformAttributes is an event's attributes: PlatformCommonAttributes from
// the envelope, then its payload message's PlatformRoutingAttributes.
func PlatformAttributes(e *pev1.PlatformEvent) map[string]string {
	attrs := map[string]string{
		"project":          e.GetProject(),
		"environment":      e.GetEnvironment().GetName(),
		"environment_id":   e.GetEnvironment().GetId(),
		"environment_kind": e.GetEnvironment().GetKind(),
		"workload":         e.GetWorkload(),
		"release_version":  e.GetRelease().GetVersion(),
	}
	if payload := payloadOf(e.ProtoReflect()); payload != nil {
		fields := payload.Descriptor().Fields()
		for _, name := range platformRouting[string(payload.Descriptor().Name())] {
			if f := fields.ByName(protoreflect.Name(name)); f != nil && f.Kind() == protoreflect.StringKind && !f.IsList() {
				attrs[name] = payload.Get(f).String()
			}
		}
	}
	return attrs
}

func payloadOf(m protoreflect.Message) protoreflect.Message {
	oneof := m.Descriptor().Oneofs().ByName("payload")
	if oneof == nil {
		return nil
	}
	f := m.WhichOneof(oneof)
	if f == nil || f.Kind() != protoreflect.MessageKind {
		return nil
	}
	return m.Get(f).Message()
}

// PlatformData is trigger.payload.data: the event flattened, its envelope's
// fields and its payload's side by side under their proto names, rendered as
// tools/integrationgen's data contract says (platform.go there): strings and
// bools as is, an enum by name, bytes base64, every integer and float a JSON
// number, a Timestamp RFC 3339, a Duration "1.5s", a message an object, a
// list a list, a map an object; a field of implicit presence always present
// (its zero value included), a message or `optional` field only when set.
func PlatformData(e *pev1.PlatformEvent) map[string]any {
	m := e.ProtoReflect()
	out := map[string]any{}
	fields := m.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		if f := fields.Get(i); f.ContainingOneof() == nil {
			putField(out, m, f)
		}
	}
	if payload := payloadOf(m); payload != nil {
		pf := payload.Descriptor().Fields()
		for i := 0; i < pf.Len(); i++ {
			putField(out, payload, pf.Get(i))
		}
	}
	return out
}

func renderMessage(m protoreflect.Message) any {
	switch m.Descriptor().FullName() {
	case "google.protobuf.Timestamp":
		f := m.Descriptor().Fields()
		return time.Unix(m.Get(f.ByName("seconds")).Int(), m.Get(f.ByName("nanos")).Int()).UTC().Format(time.RFC3339Nano)
	case "google.protobuf.Duration":
		f := m.Descriptor().Fields()
		d := time.Duration(m.Get(f.ByName("seconds")).Int())*time.Second + time.Duration(m.Get(f.ByName("nanos")).Int())
		return d.String()
	case "google.protobuf.Struct":
		raw, err := protoJSONObject(m)
		if err != nil {
			return map[string]any{}
		}
		return raw
	}
	out := map[string]any{}
	fields := m.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		putField(out, m, fields.Get(i))
	}
	return out
}

// protoJSONObject is a google.protobuf.Struct as the object it encodes.
func protoJSONObject(m protoreflect.Message) (map[string]any, error) {
	raw, err := proto.Marshal(m.Interface())
	if err != nil {
		return nil, err
	}
	s := &structpb.Struct{}
	if err := proto.Unmarshal(raw, s); err != nil {
		return nil, err
	}
	return s.AsMap(), nil
}

// putField sets out[f's name] when the contract says the field is present.
func putField(out map[string]any, m protoreflect.Message, f protoreflect.FieldDescriptor) {
	if f.HasPresence() && !f.IsList() && !f.IsMap() && !m.Has(f) {
		return
	}
	v := m.Get(f)
	switch {
	case f.IsList():
		list := v.List()
		items := make([]any, 0, list.Len())
		for i := 0; i < list.Len(); i++ {
			if r, ok := renderSingular(f, list.Get(i)); ok {
				items = append(items, r)
			}
		}
		out[string(f.Name())] = items
	case f.IsMap():
		obj := map[string]any{}
		v.Map().Range(func(k protoreflect.MapKey, mv protoreflect.Value) bool {
			if r, ok := renderSingular(f.MapValue(), mv); ok {
				obj[k.String()] = r
			}
			return true
		})
		out[string(f.Name())] = obj
	default:
		if r, ok := renderSingular(f, v); ok {
			out[string(f.Name())] = r
		}
	}
}

// renderSingular is one value of f's kind. A float that JSON cannot carry
// (NaN, ±Inf) is left out (ok false) rather than stored as a number it is
// not: a filter reading it then fails, visibly, instead of comparing a lie.
func renderSingular(f protoreflect.FieldDescriptor, v protoreflect.Value) (any, bool) {
	switch f.Kind() {
	case protoreflect.StringKind:
		return v.String(), true
	case protoreflect.BoolKind:
		return v.Bool(), true
	case protoreflect.BytesKind:
		return base64.StdEncoding.EncodeToString(v.Bytes()), true
	case protoreflect.EnumKind:
		if ev := f.Enum().Values().ByNumber(v.Enum()); ev != nil {
			return string(ev.Name()), true
		}
		return strconv.Itoa(int(v.Enum())), true
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return v.Int(), true
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return v.Uint(), true
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		x := v.Float()
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, false
		}
		return x, true
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return renderMessage(v.Message()), true
	}
	return nil, false
}
