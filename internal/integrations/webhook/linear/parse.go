// Copyright (c) 2025 Reliant Labs

// Package linear translates Linear webhook deliveries into trigger events. It
// is pure: no I/O, no signature checking, no knowledge of triggers. The
// webhook package's LinearProvider verifies a delivery and hands the body
// here.
//
// There is one Reliant OAuth app in Linear, and Linear creates one webhook
// for it in every workspace that authorizes it, all posting to
// <PUBLIC_URL>/integrations/linear/events and all signed with the app's one
// webhook secret. A delivery carries a whole workspace's changes.
//
// Routing is access-gated by team. Every event is keyed by its workspace
// (AccountKey = organizationId) AND its team (ResourceKey = the team id), and
// reaches only triggers whose owner's own Linear connection recently reported
// that team as visible (internal/integrations/linearaccess) and whose own
// connection is to that workspace. An event whose team cannot be read from
// the signed payload is dropped here: it is never routed to the whole
// workspace. The app being uninstalled from a workspace becomes a revocation
// of that workspace's grants.
//
// The recorded payload (trigger.payload.data) is a trimmed copy: the fields an
// agent or a filter needs, long text capped, emails dropped. Titles,
// descriptions, comment bodies and names are written by workspace users, are
// untrusted, and are marked x-untrusted in the manifest.
//
// Payload shapes are Linear's webhook payload types (IssueWebhookPayload,
// CommentWebhookPayload, OAuthAppWebhookPayload in Linear's GraphQL schema)
// and linear.app/developers/webhooks.
package linear

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/provenance"
)

const (
	// ProviderID is the integration id and the {provider} path segment.
	ProviderID = "linear"
	// SecretEnv names the Linear app's webhook signing secret.
	SecretEnv = "RELIANT_LINEAR_WEBHOOK_SECRET" //nolint:gosec // G101: the NAME of an env var, not a secret

	// SignatureHeader carries the hex HMAC-SHA256 of the raw body.
	SignatureHeader = "Linear-Signature"
	// DeliveryHeader is a UUID Linear gives each delivery. It is NOT signed.
	DeliveryHeader = "Linear-Delivery"

	// MaxText caps every long text recorded (title, description, comment
	// body), as GitHub's projection does.
	MaxText = 16 << 10
	// MaxName caps a name (team, state, label, project, person).
	MaxName = 256
	// MaxData caps one event's recorded data, encoded: the longest texts are
	// halved until it fits.
	MaxData = 64 << 10
	// MaxLabels caps the labels recorded on an issue, and the issue.labeled
	// events one delivery produces.
	MaxLabels = 50
)

// Event is one trigger event a delivery carries, before routing.
type Event struct {
	// Type is one of the manifest's event types: issue.created, ...
	Type string
	// AccountKey is the Linear workspace (organizationId).
	AccountKey string
	// ResourceKey is the issue's team id. Never empty.
	ResourceKey string
	// DeliveryID is the dedupe key: a hash of the signed body without its
	// webhookTimestamp, the type, and the label for issue.labeled. It is the
	// same for Linear's retries of one change and for any replay of it,
	// whatever unsigned Linear-Delivery header a replay carries.
	DeliveryID string
	OccurredAt time.Time
	Attributes map[string]string
	Data       map[string]any
	Sender     *core.TriggerSender
	// Echo is what the event says about itself, for attributing it to a
	// write a run of Reliant's made (internal/triggers' origin enricher). It
	// is computed from the raw payload, never from the trimmed Data.
	Echo *provenance.Echo
}

// Parsed is what one delivery means.
type Parsed struct {
	// OrganizationID is the workspace the delivery is about.
	OrganizationID string
	Events         []Event
	// Revocations end access: the app was uninstalled from a workspace.
	Revocations []core.IntegrationAccessRevocation
	// Dropped counts changes of a known kind that were not turned into an
	// event because the payload did not say which team they belong to.
	Dropped int
}

// Timestamp is the delivery's webhookTimestamp, the time Linear sent it, read
// from the SIGNED body. Linear-Timestamp, a header, is not signed and is
// never read.
func Timestamp(body []byte) (time.Time, error) {
	var env struct {
		WebhookTimestamp *float64 `json:"webhookTimestamp"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return time.Time{}, fmt.Errorf("linear: body is not JSON: %w", err)
	}
	if env.WebhookTimestamp == nil || *env.WebhookTimestamp <= 0 || math.IsInf(*env.WebhookTimestamp, 0) {
		return time.Time{}, errors.New("linear: body has no webhookTimestamp")
	}
	return time.UnixMilli(int64(*env.WebhookTimestamp)).UTC(), nil
}

type envelope struct {
	Action         string                     `json:"action"`
	Type           string                     `json:"type"`
	Actor          *actor                     `json:"actor"`
	CreatedAt      string                     `json:"createdAt"`
	Data           json.RawMessage            `json:"data"`
	URL            string                     `json:"url"`
	UpdatedFrom    map[string]json.RawMessage `json:"updatedFrom"`
	OrganizationID string                     `json:"organizationId"`
}

type actor struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Name string `json:"name"`
}

type named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type team struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

type state struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type issue struct {
	ID          string   `json:"id"`
	Identifier  string   `json:"identifier"`
	Title       string   `json:"title"`
	Description *string  `json:"description"`
	URL         string   `json:"url"`
	Priority    *float64 `json:"priority"`
	StateID     string   `json:"stateId"`
	State       *state   `json:"state"`
	TeamID      string   `json:"teamId"`
	Team        *team    `json:"team"`
	ProjectID   *string  `json:"projectId"`
	Project     *named   `json:"project"`
	AssigneeID  *string  `json:"assigneeId"`
	Assignee    *named   `json:"assignee"`
	LabelIDs    []string `json:"labelIds"`
	Labels      []named  `json:"labels"`
}

type comment struct {
	ID       string  `json:"id"`
	Body     string  `json:"body"`
	IssueID  *string `json:"issueId"`
	ParentID *string `json:"parentId"`
	// Issue is IssueChildWebhookPayload: null for a comment on a document,
	// a project update or an initiative update.
	Issue *struct {
		ID         string `json:"id"`
		Identifier string `json:"identifier"`
		Title      string `json:"title"`
		URL        string `json:"url"`
		TeamID     string `json:"teamId"`
		Team       *team  `json:"team"`
	} `json:"issue"`
}

// Parse turns a verified delivery body into the events and revocations it
// carries. A type or action no trigger listens to yields neither, and is not
// an error: the receiver acks it.
func Parse(body []byte) (*Parsed, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("linear: body is not JSON: %w", err)
	}
	out := &Parsed{OrganizationID: strings.TrimSpace(env.OrganizationID)}
	if out.OrganizationID == "" {
		return nil, errors.New("linear: delivery names no organizationId")
	}
	if env.Type == "OAuthApp" {
		if env.Action == "revoked" {
			// The app was uninstalled from this workspace: every grant in
			// it ends, for everyone. Nothing else is in the delivery.
			out.Revocations = []core.IntegrationAccessRevocation{{AccountKey: out.OrganizationID}}
		}
		return out, nil
	}
	hash, err := contentHash(body)
	if err != nil {
		return nil, err
	}
	p := parser{env: env, hash: hash, out: out}
	switch {
	case env.Type == "Issue" && (env.Action == "create" || env.Action == "update"):
		err = p.issue()
	case env.Type == "Comment" && env.Action == "create":
		err = p.comment()
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// contentHash is the SHA-256 of the signed body with its webhookTimestamp
// removed, in a canonical encoding (keys sorted, numbers as sent). Linear's
// retries of one change carry the same content; a replay cannot change it
// without breaking the signature.
func contentHash(body []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return "", fmt.Errorf("linear: body is not a JSON object: %w", err)
	}
	delete(doc, "webhookTimestamp")
	canonical, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("linear: re-encode body: %w", err)
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

type parser struct {
	env  envelope
	hash string
	out  *Parsed
}

func (p *parser) emit(typ, team, suffix string, attrs map[string]string, data map[string]any, echo *provenance.Echo) {
	id := p.hash + ":" + typ
	if suffix != "" {
		id += ":" + suffix
	}
	var at time.Time
	if t, err := time.Parse(time.RFC3339Nano, p.env.CreatedAt); err == nil {
		at = t.UTC()
	}
	fit(data)
	p.out.Events = append(p.out.Events, Event{
		Type: typ, AccountKey: p.out.OrganizationID, ResourceKey: team, DeliveryID: id,
		OccurredAt: at, Attributes: attrs, Data: data, Sender: p.sender(), Echo: echo,
	})
}

// sender is trigger.sender: kind linear, id the actor's Linear id. Only a
// person is verified; an OAuth client, an integration or an actor Linear no
// longer has (null) is not. A delivery without an actor still names one, so
// a filter on trigger.sender.verified can drop it.
func (p *parser) sender() *core.TriggerSender {
	a := p.env.Actor
	if a == nil || strings.TrimSpace(a.ID) == "" {
		return &core.TriggerSender{Kind: core.TriggerSenderKindLinear}
	}
	return &core.TriggerSender{
		Kind: core.TriggerSenderKindLinear, ID: a.ID, DisplayName: cut(a.Name, MaxName),
		Verified: a.Type == "user",
	}
}

// teamOf is an issue's team id: teamId, which Linear always sends, checked
// against team.id when both are present. A payload that names no team, or
// two, has none.
func teamOf(teamID string, t *team) string {
	id := strings.TrimSpace(teamID)
	if t != nil && strings.TrimSpace(t.ID) != "" {
		if id == "" {
			id = strings.TrimSpace(t.ID)
		} else if id != strings.TrimSpace(t.ID) {
			return ""
		}
	}
	return id
}

// updatedFields maps the updatedFrom keys issue.updated reports to the names
// in its `changed` list, in that order.
var updatedFields = [][2]string{
	{"title", "title"}, {"description", "description"}, {"priority", "priority"}, {"estimate", "estimate"},
	{"dueDate", "due_date"}, {"projectId", "project"}, {"cycleId", "cycle"}, {"teamId", "team"}, {"parentId", "parent"},
}

func (p *parser) issue() error {
	var is issue
	if err := json.Unmarshal(p.env.Data, &is); err != nil {
		return fmt.Errorf("linear: Issue data: %w", err)
	}
	teamID := teamOf(is.TeamID, is.Team)
	if teamID == "" || is.ID == "" {
		p.out.Dropped++
		return nil
	}
	base := issueAttributes(is, teamID)
	data := issueData(is, teamID)
	// Each event's echo carries only the one value its event reports (the
	// label added, the state now, the new assignee), so it is matched on that
	// alone: one update that adds a label and moves the state is two events,
	// each judged on its own.
	echo := func(typ string) *provenance.Echo {
		scope := provenance.LinearScope(is.ID)
		return &provenance.Echo{
			EventType: typ, Scope: scope, AltScope: provenance.LinearScope(is.Identifier), Target: scope,
			Correlation: provenance.Correlation{ObjectKind: provenance.KindIssue},
		}
	}
	with := func(extra map[string]any) map[string]any {
		d := map[string]any{"issue": data}
		for k, v := range extra {
			d[k] = v
		}
		return d
	}
	labelEvent := func(labelID string) {
		name := ""
		for _, l := range is.Labels {
			if l.ID == labelID {
				name = cut(l.Name, MaxName)
			}
		}
		attrs := copyAttrs(base)
		attrs["label"] = name
		e := echo("issue.labeled")
		e.Label = labelID
		p.emit("issue.labeled", teamID, labelID, attrs, with(map[string]any{"label": map[string]any{"id": labelID, "name": name}}), e)
	}

	if p.env.Action == "create" {
		// Only the creation names the issue as its object: a write that
		// created it is matched by that id, and no later change is.
		created := echo("issue.created")
		created.ObjectID = is.ID
		p.emit("issue.created", teamID, "", base, with(nil), created)
		for _, id := range capLabels(dedupe(is.LabelIDs)) {
			labelEvent(id)
		}
		return nil
	}

	from := p.env.UpdatedFrom
	if prev, ok := from["labelIds"]; ok {
		var before []string
		_ = json.Unmarshal(prev, &before) // null: there were none
		var added []string
		for _, id := range dedupe(is.LabelIDs) {
			if !slices.Contains(before, id) {
				added = append(added, id)
			}
		}
		for _, id := range capLabels(added) {
			labelEvent(id)
		}
	}
	if prev, ok := from["stateId"]; ok {
		e := echo("issue.state_changed")
		e.State = is.StateID
		if e.State == "" && is.State != nil {
			e.State = is.State.ID
		}
		p.emit("issue.state_changed", teamID, "", base, with(map[string]any{"previous_state_id": rawString(prev)}), e)
	}
	if prev, ok := from["assigneeId"]; ok && is.AssigneeID != nil && *is.AssigneeID != "" {
		e := echo("issue.assigned")
		e.Assignees = []string{*is.AssigneeID}
		p.emit("issue.assigned", teamID, "", base, with(map[string]any{"previous_assignee_id": rawString(prev)}), e)
	}
	var changed []any
	for _, f := range updatedFields {
		if _, ok := from[f[0]]; ok {
			changed = append(changed, f[1])
		}
	}
	if len(changed) != 0 {
		p.emit("issue.updated", teamID, "", base, with(map[string]any{"changed": changed}), echo("issue.updated"))
	}
	return nil
}

func (p *parser) comment() error {
	var c comment
	if err := json.Unmarshal(p.env.Data, &c); err != nil {
		return fmt.Errorf("linear: Comment data: %w", err)
	}
	// Only a comment on an issue fires, and only when the payload itself
	// says which team that issue is in: a comment on a document or an
	// update has no issue, and an issue object without a team is never
	// guessed at.
	if c.ID == "" || c.IssueID == nil || *c.IssueID == "" || c.Issue == nil || c.Issue.ID != *c.IssueID {
		p.out.Dropped++
		return nil
	}
	teamID := teamOf(c.Issue.TeamID, c.Issue.Team)
	if teamID == "" {
		p.out.Dropped++
		return nil
	}
	teamKey := ""
	if c.Issue.Team != nil {
		teamKey = cut(c.Issue.Team.Key, MaxName)
	}
	parent := ""
	if c.ParentID != nil {
		parent = *c.ParentID
	}
	isReply := "false"
	if parent != "" {
		isReply = "true"
	}
	cm := map[string]any{"id": c.ID, "body": cut(c.Body, MaxText)}
	if p.env.URL != "" {
		cm["url"] = p.env.URL
	}
	if parent != "" {
		cm["parent_id"] = parent
	}
	scope := provenance.LinearScope(c.Issue.ID)
	echo := &provenance.Echo{
		EventType: "comment.created", Scope: scope, AltScope: provenance.LinearScope(c.Issue.Identifier), Target: scope,
		ObjectID: c.ID,
		Correlation: provenance.Correlation{
			// Over the raw body, before Data cuts it, so a long comment still
			// matches the digest of what was written.
			ObjectKind: provenance.KindComment, BodySHA256: provenance.BodyDigest(c.Body),
		},
	}
	p.emit("comment.created", teamID, "", map[string]string{"team": teamKey, "team_id": teamID, "is_reply": isReply},
		map[string]any{"comment": cm, "issue": map[string]any{
			"id": c.Issue.ID, "identifier": c.Issue.Identifier, "title": cut(c.Issue.Title, MaxText), "url": c.Issue.URL,
		}}, echo)
	return nil
}

// priorityNames are Linear's priority numbers.
var priorityNames = map[float64]string{0: "none", 1: "urgent", 2: "high", 3: "medium", 4: "low"}

func priorityOf(is issue) string {
	if is.Priority == nil {
		return ""
	}
	return priorityNames[*is.Priority]
}

func issueAttributes(is issue, teamID string) map[string]string {
	attrs := map[string]string{
		"team": "", "team_id": teamID, "project": "", "project_id": "", "state": "", "state_type": "",
		"priority": priorityOf(is), "assignee_id": "",
	}
	if is.Team != nil {
		attrs["team"] = cut(is.Team.Key, MaxName)
	}
	if is.ProjectID != nil {
		attrs["project_id"] = *is.ProjectID
	}
	if is.Project != nil && attrs["project_id"] != "" {
		attrs["project"] = cut(is.Project.Name, MaxName)
	}
	if is.State != nil {
		attrs["state"] = cut(is.State.Name, MaxName)
		attrs["state_type"] = is.State.Type
	}
	if is.AssigneeID != nil {
		attrs["assignee_id"] = *is.AssigneeID
	}
	return attrs
}

func issueData(is issue, teamID string) map[string]any {
	t := map[string]any{"id": teamID}
	if is.Team != nil {
		t["key"] = cut(is.Team.Key, MaxName)
		t["name"] = cut(is.Team.Name, MaxName)
	}
	st := map[string]any{"id": is.StateID}
	if is.State != nil {
		if st["id"] == "" {
			st["id"] = is.State.ID
		}
		st["name"] = cut(is.State.Name, MaxName)
		st["type"] = is.State.Type
	}
	out := map[string]any{
		"id": is.ID, "identifier": is.Identifier, "title": cut(is.Title, MaxText), "url": is.URL,
		"team": t, "state": st,
	}
	if is.Description != nil {
		out["description"] = cut(*is.Description, MaxText)
	}
	if pr := priorityOf(is); pr != "" {
		out["priority"] = pr
	}
	if is.ProjectID != nil && *is.ProjectID != "" {
		pj := map[string]any{"id": *is.ProjectID}
		if is.Project != nil {
			pj["name"] = cut(is.Project.Name, MaxName)
		}
		out["project"] = pj
	}
	if is.AssigneeID != nil && *is.AssigneeID != "" {
		as := map[string]any{"id": *is.AssigneeID}
		if is.Assignee != nil {
			as["name"] = cut(is.Assignee.Name, MaxName)
		}
		out["assignee"] = as
	}
	labels := []any{}
	for _, l := range is.Labels {
		if len(labels) == MaxLabels {
			break
		}
		labels = append(labels, cut(l.Name, MaxName))
	}
	out["labels"] = labels
	return out
}

// fitted are the texts fit may shorten, as (object, field) in data.
var fitted = [][2]string{{"issue", "description"}, {"comment", "body"}, {"issue", "title"}}

// fit halves the longest of data's long texts, then drops labels from the
// end, until data encodes within MaxData. Escaping can make a capped text
// several times longer encoded.
func fit(data map[string]any) {
	for range 64 {
		b, err := json.Marshal(data)
		if err != nil || len(b) <= MaxData {
			return
		}
		var obj map[string]any
		field, longest := "", -1
		for _, f := range fitted {
			o, _ := data[f[0]].(map[string]any)
			if v, ok := o[f[1]].(string); ok && len(v) > longest {
				obj, field, longest = o, f[1], len(v)
			}
		}
		if is, _ := data["issue"].(map[string]any); longest < 1<<10 {
			// The texts are short already: the label names are what is
			// long, so the last ones go.
			if labels, _ := is["labels"].([]any); len(labels) != 0 {
				is["labels"] = labels[:len(labels)-1]
				continue
			}
		}
		if longest <= 0 {
			return
		}
		obj[field] = cut(obj[field].(string), longest/2)
	}
}

// rawString is a JSON string value, "" for null or anything else.
func rawString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func copyAttrs(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func dedupe(ids []string) []string {
	var out []string
	for _, id := range ids {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func capLabels(ids []string) []string {
	if len(ids) > MaxLabels {
		return ids[:MaxLabels]
	}
	return ids
}

// cut shortens s to at most n bytes without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
