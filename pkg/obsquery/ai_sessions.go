package obsquery

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/observe/genai"
)

// AI sessions and users: the GenAI trace view's Sessions and Users lists. One
// row per conversation (gen_ai.conversation.id) or per user (user.id), over the
// AI spans of otel_traces in the scope, with the group's totals: how many
// traces, model calls, tool calls and agent turns it made, how many failed,
// the tokens it spent, the cost its provider or gateway reported, and the
// models it used. The same read serves a project's local ClickStack and the
// control plane's per-org database, so the local and hosted answers agree.
//
// Every function here is pure, like rum_sessions.go: Compile builds a Stmt,
// Parse reads the rows the caller's connection returned, and ListAISessions
// runs both through the caller's Runner.
//
// What counts, and how, is the AI hub's (pkg/obsbuiltin's AI dashboards), so a
// session's figures add up to what the hub shows over the same range:
//
//   - an AI span is one with gen_ai.operation.name, or a workflow node's span
//     (forge.ai.node.id or forge.ai.run.id without an operation);
//   - a model call is a chat, text_completion, generate_content or embeddings
//     operation; a tool call execute_tool; an agent turn invoke_agent;
//   - a failure is an AI span with an error status whose error.type is not
//     canceled: a cancellation is never a failure;
//   - tokens are summed over model calls only, so an agent span that repeats
//     its calls' totals is not counted twice;
//   - cost is the one REPORTED on a model call (forge.ai.cost.usd, else
//     Reliant's earlier reliant.cost_usd). A group none of whose calls
//     reported one has a nil CostUSD, never $0, and CostCalls says how many
//     calls the figure covers. No figure is an estimate.
//
// The group key is read from the span's own attributes, never the resource's.
// An AI span without it (a call made outside any conversation, or for no
// user) belongs to no group and is in no row: the lists are of the groups the
// spans name, not a partition of every AI span. A conversation is keyed by
// gen_ai.conversation.id alone. Other conventions' session ids (OpenInference's
// session.id, OpenLLMetry's association session_id) are mapped onto it at
// ingest by pkg/observe/genai/conventions, on spans identified as that
// convention only, so a browser span's session.id never becomes a
// conversation; a read that fell back to session.id here would disagree with
// the ingest mapping, and with the trace-list filter that drills into a row.
//
// The figures are those of the spans inside the scope's range: a conversation
// that began before the range shows only the part in it. Pages are keyset
// pages over a fixed range; a group that gains spans while it is paged (a
// range ending now) moves to the top and may be seen twice or skipped, as on
// any list ordered by recency.

// AI session limits.
const (
	DefaultAISessionLimit = 25
	MaxAISessionLimit     = 100

	// MaxRangeAISessions is the longest window the lists read: they aggregate
	// raw spans, whose retention is the trace one.
	MaxRangeAISessions = MaxRangeTraces

	// MaxAISessionModels caps AISession.Models; ModelCount is the full count.
	MaxAISessionModels = 5
)

// AISessionBy is what ListAISessions groups AI spans by.
type AISessionBy string

// The groupings.
const (
	// AISessionByConversation groups by gen_ai.conversation.id (in Reliant,
	// the root chat): the Sessions list, the "thread" view. It is the zero
	// value's meaning too.
	AISessionByConversation AISessionBy = "conversation"
	// AISessionByUser groups by user.id: the Users list.
	AISessionByUser AISessionBy = "user"
)

// Key is the span attribute the grouping reads: genai.AttrConversationID or
// genai.AttrUserID. It is "" for an unknown grouping.
func (b AISessionBy) Key() string {
	switch b {
	case "", AISessionByConversation:
		return genai.AttrConversationID
	case AISessionByUser:
		return genai.AttrUserID
	}
	return ""
}

// TraceFilters are the scope filters that narrow a trace list (TraceQuery's
// Scope.Filters) to the traces of one row, the drill-down from a session or a
// user to its traces: a span with the row's key, and a GenAI span (the one the
// trace view's GenAI lens turns on for). Both read the span's own attributes
// (span.attr.<key>), exactly as the grouping does; the allowlisted
// gen_ai.conversation.id also reads the resource's. A trace list keeps a trace
// when any of its spans matches each filter.
func (b AISessionBy) TraceFilters(key string) []AttrFilter {
	return []AttrFilter{
		{Key: "span.attr." + b.Key(), Op: "eq", Value: key},
		{Key: "span.attr." + genai.AttrOperationName, Op: "exists"},
	}
}

// CheckAISessionKey refuses a group key that is empty, longer than a filter
// value may be (1024 bytes), not UTF-8, or holds a control character. Ids are
// opaque (a UUID, an SDK's session id, a user id), so nothing narrower is
// assumed; the key is a bound parameter either way.
func CheckAISessionKey(key string) error {
	if key == "" || len(key) > maxPanelValueLen {
		return invalid("key must be 1-%d bytes", maxPanelValueLen)
	}
	if !utf8.ValidString(key) || strings.IndexFunc(key, unicode.IsControl) >= 0 {
		return invalid("key must be UTF-8 text without control characters")
	}
	return nil
}

// AISessionsQuery is a ListAISessions request.
type AISessionsQuery struct {
	// Scope bounds the read: the database, environments, instances and
	// services, and the range (at most MaxRangeAISessions). Its Filters apply
	// as they do to the trace list: a resource-level filter picks the spans
	// counted, and a span-level one keeps a group when ANY of its AI spans
	// matches, with the group's totals over all of its spans. A filter on an
	// attribute only non-AI spans carry (http.route) matches no group.
	Scope Scope
	// By is the grouping; zero is AISessionByConversation.
	By AISessionBy
	// Key narrows the list to the one group with this key (the header of a
	// session's or a user's page); empty lists every group. See
	// CheckAISessionKey.
	Key string
	// FailedOnly keeps groups with at least one failed AI span.
	FailedOnly bool
	// Limit is the page size, 1-MaxAISessionLimit; 0 is
	// DefaultAISessionLimit. The statement fetches one more.
	Limit  int
	Cursor *AISessionCursor
}

// AISessionCursor is the keyset position of the last row of a page.
type AISessionCursor struct {
	LastNano int64  `json:"t"`
	Key      string `json:"k"`
	Finger   string `json:"f"`
}

// AISession is one conversation or user and its totals over the range.
type AISession struct {
	// Key is the group's gen_ai.conversation.id, or its user.id.
	Key string
	// UserID is a user.id the group's spans carry, "" when none does; under
	// AISessionByUser it is Key. Users counts the distinct ones, so a
	// conversation more than one user took part in says so.
	UserID string
	Users  uint64
	// Conversations counts the distinct gen_ai.conversation.id values the
	// group's spans carry: a user's conversations, or 1 for a conversation.
	Conversations uint64
	// FirstSeen is the start of the group's first AI span in the range;
	// LastSeen the end of its last one.
	FirstSeen, LastSeen time.Time
	// Traces is the distinct traces the group's AI spans are in.
	Traces uint64
	// ModelCalls, ToolCalls and AgentTurns count the group's spans of each
	// kind; Failed its failed AI spans of any kind.
	ModelCalls, ToolCalls, AgentTurns, Failed uint64
	// The tokens of the group's model calls, as the provider counted them.
	InputTokens, OutputTokens, CacheReadTokens, CacheWriteTokens, ReasoningTokens uint64
	// CostUSD is the sum of the costs its model calls REPORTED, nil when none
	// did (never 0 for unreported); CostCalls is how many calls carried one.
	// A CostCalls below ModelCalls means the figure covers part of the spend.
	CostUSD   *float64
	CostCalls uint64
	// Models are up to MaxAISessionModels of the models its calls used
	// (gen_ai.response.model, else gen_ai.request.model), sorted; ModelCount
	// is how many distinct ones there were.
	Models     []string
	ModelCount uint64
}

// Duration is the span from the group's first AI span to the end of its last.
func (s AISession) Duration() time.Duration { return s.LastSeen.Sub(s.FirstSeen) }

// AISessionsPage is one page of ListAISessions.
type AISessionsPage struct {
	// Sessions are newest first: the group seen last at the top.
	Sessions []AISession
	// NextCursor continues after the last returned row; "" on the last page.
	NextCursor string
}

// Fingerprint identifies the query a cursor belongs to. The time range is
// deliberately not part of it.
func (q AISessionsQuery) Fingerprint() string {
	parts := append([]string{"ai-sessions", q.By.Key()}, q.Scope.Fingerprint()...)
	return fingerprint(append(parts, q.Key, strconv.FormatBool(q.FailedOnly))...)
}

// NextCursor builds the page token that continues after the row last seen at
// last with key.
func (q AISessionsQuery) NextCursor(last time.Time, key string) string {
	return encodeCursor(AISessionCursor{LastNano: last.UnixNano(), Key: key, Finger: q.Fingerprint()})
}

// DecodeAISessionCursor parses a page token; "" is no cursor.
func DecodeAISessionCursor(tok string) (*AISessionCursor, error) {
	if tok == "" {
		return nil, nil
	}
	var c AISessionCursor
	if err := decodeCursor(tok, &c); err != nil || c.Finger == "" || c.Key == "" {
		return nil, invalid("page_token is malformed")
	}
	return &c, nil
}

func (q AISessionsQuery) limit() int {
	if q.Limit == 0 {
		return DefaultAISessionLimit
	}
	return q.Limit
}

// spanAttr is a span attribute of a constant key (never caller text).
func spanAttr(key string) string { return "SpanAttributes['" + key + "']" }

// aiSessionWith are the per-span expressions the statement aggregates, as WITH
// aliases (the AI hub's definitions; see the file comment). group_key is
// prepended by Compile.
var aiSessionWith = func() string {
	op := spanAttr(genai.AttrOperationName)
	either := func(key, fallback string) string {
		return "if(" + spanAttr(key) + " != '', " + spanAttr(key) + ", " + spanAttr(fallback) + ")"
	}
	return strings.Join([]string{
		op + " AS ai_op",
		"ai_op IN ('" + strings.Join([]string{genai.OpChat, genai.OpTextCompletion, genai.OpGenerateContent, genai.OpEmbeddings}, "', '") + "') AS ai_is_call",
		"(StatusCode IN ('Error', 'STATUS_CODE_ERROR') AND " + spanAttr(genai.AttrErrorType) + " != '" + genai.ErrorTypeCanceled + "') AS ai_failed",
		"if(" + spanAttr(genai.AttrResponseModel) + " != '', " + spanAttr(genai.AttrResponseModel) + ", " + spanAttr(genai.AttrRequestModel) + ") AS ai_model",
		"toFloat64OrNull(" + either(genai.AttrCostUSD, genai.AttrCostUSDReliant) + ") AS ai_cost",
		spanAttr(genai.AttrUserID) + " AS ai_user",
		spanAttr(genai.AttrConversationID) + " AS ai_conv",
	}, ",\n     ")
}()

// aiSpanCond is the AI span predicate.
var aiSpanCond = "(ai_op != '' OR " + spanAttr(genai.AttrNodeID) + " != '' OR " + spanAttr(genai.AttrRunID) + " != '')"

// aiSessionCols is the select list, in the order Parse scans.
var aiSessionCols = strings.Join([]string{
	"group_key",
	"anyIf(ai_user, ai_user != '') AS user_id",
	"uniqExactIf(ai_user, ai_user != '') AS users",
	"uniqExactIf(ai_conv, ai_conv != '') AS conversations",
	"min(Timestamp) AS first_seen",
	"max(addNanoseconds(Timestamp, Duration)) AS last_seen",
	"uniqExact(TraceId) AS traces",
	"countIf(ai_is_call) AS model_calls",
	"countIf(ai_op = '" + genai.OpExecuteTool + "') AS tool_calls",
	"countIf(ai_op = '" + genai.OpInvokeAgent + "') AS agent_turns",
	"countIf(ai_failed) AS failed",
	"sumIf(toUInt64OrZero(" + spanAttr(genai.AttrUsageInputTokens) + "), ai_is_call) AS input_tokens",
	"sumIf(toUInt64OrZero(" + spanAttr(genai.AttrUsageOutputTokens) + "), ai_is_call) AS output_tokens",
	"sumIf(toUInt64OrZero(if(" + spanAttr(genai.AttrUsageCacheReadInputTokens) + " != '', " + spanAttr(genai.AttrUsageCacheReadInputTokens) + ", " + spanAttr(genai.AttrUsageCacheReadInputTokensLegacy) + ")), ai_is_call) AS cache_read_tokens",
	"sumIf(toUInt64OrZero(if(" + spanAttr(genai.AttrUsageCacheCreationInputTokens) + " != '', " + spanAttr(genai.AttrUsageCacheCreationInputTokens) + ", " + spanAttr(genai.AttrUsageCacheCreationInputTokensLegacy) + ")), ai_is_call) AS cache_write_tokens",
	"sumIf(toUInt64OrZero(" + spanAttr(genai.AttrUsageReasoningOutputTokens) + "), ai_is_call) AS reasoning_tokens",
	"sumIf(ai_cost, ai_is_call) AS cost_usd",
	"countIf(ai_is_call AND ai_cost IS NOT NULL) AS cost_calls",
	"arraySort(groupUniqArrayIf(" + strconv.Itoa(MaxAISessionModels) + ")(ai_model, ai_is_call AND ai_model != '')) AS models",
	"uniqExactIf(ai_model, ai_is_call AND ai_model != '') AS model_count",
}, ",\n       ")

// Compile builds the list statement. Columns: aiSessionCols. At most limit+1
// rows, the group seen last first.
func (q AISessionsQuery) Compile() (Stmt, error) {
	if err := q.Scope.validate(MaxRangeAISessions); err != nil {
		return Stmt{}, err
	}
	key := q.By.Key()
	if key == "" {
		return Stmt{}, invalid("unknown grouping %q: use %q or %q", string(q.By), AISessionByConversation, AISessionByUser)
	}
	if q.Limit < 0 || q.Limit > MaxAISessionLimit {
		return Stmt{}, invalid("page size must be 1-%d", MaxAISessionLimit)
	}
	if q.Key != "" {
		if err := CheckAISessionKey(q.Key); err != nil {
			return Stmt{}, err
		}
	}
	if q.Cursor != nil && q.Cursor.Finger != q.Fingerprint() {
		return Stmt{}, invalid("page_token does not belong to this query")
	}
	b := newBuilder(q.Scope)
	conds := []string{b.rangeCond("Timestamp", q.Scope)}
	sc, having, err := b.scopeParts(SigTraces, q.Scope, true)
	if err != nil {
		return Stmt{}, err
	}
	conds = append(conds, sc...)
	conds = append(conds, aiSpanCond, "group_key != ''")
	if q.Key != "" {
		conds = append(conds, "group_key = "+b.str(q.Key))
	}
	if q.FailedOnly {
		having = append(having, "failed > 0")
	}
	if c := q.Cursor; c != nil {
		having = append(having, "(last_seen, group_key) < (fromUnixTimestamp64Nano("+b.i64(c.LastNano)+"), "+b.str(c.Key)+")")
	}
	havingSQL := ""
	if len(having) > 0 {
		havingSQL = "HAVING " + strings.Join(having, "\n   AND ") + "\n"
	}
	sql := "WITH " + spanAttr(key) + " AS group_key,\n     " + aiSessionWith + "\n" +
		"SELECT " + aiSessionCols + "\n" +
		"FROM " + b.table(q.Scope, "otel_traces") + "\n" + where(conds) + "\n" +
		"GROUP BY group_key\n" + havingSQL +
		"ORDER BY last_seen DESC, group_key DESC\nLIMIT " + strconv.Itoa(q.limit()+1)
	return b.stmt(sql), nil
}

// Parse reads the rows of Compile's statement. The caller closes rows.
func (q AISessionsQuery) Parse(rows Rows) (AISessionsPage, error) {
	limit := q.limit()
	page := AISessionsPage{Sessions: []AISession{}}
	for rows.Next() {
		var s AISession
		if err := rows.Scan(&s.Key, &s.UserID, &s.Users, &s.Conversations, &s.FirstSeen, &s.LastSeen, &s.Traces,
			&s.ModelCalls, &s.ToolCalls, &s.AgentTurns, &s.Failed,
			&s.InputTokens, &s.OutputTokens, &s.CacheReadTokens, &s.CacheWriteTokens, &s.ReasoningTokens,
			&s.CostUSD, &s.CostCalls, &s.Models, &s.ModelCount); err != nil {
			return AISessionsPage{}, err
		}
		if len(page.Sessions) == limit {
			last := page.Sessions[limit-1]
			page.NextCursor = q.NextCursor(last.LastSeen, last.Key)
			break
		}
		if s.Models == nil {
			s.Models = []string{}
		}
		page.Sessions = append(page.Sessions, s)
	}
	if err := rows.Err(); err != nil {
		return AISessionsPage{}, err
	}
	return page, nil
}

// ListAISessions compiles q, runs it on run and parses the page.
func ListAISessions(ctx context.Context, run Runner, q AISessionsQuery) (AISessionsPage, error) {
	st, err := q.Compile()
	if err != nil {
		return AISessionsPage{}, err
	}
	rows, err := run(ctx, st)
	if err != nil {
		return AISessionsPage{}, err
	}
	defer rows.Close()
	return q.Parse(rows)
}
