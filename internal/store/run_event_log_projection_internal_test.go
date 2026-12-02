// Copyright (c) 2025 Reliant Labs
package store

import (
	"encoding/json"
	"reflect"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatmarkers"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
)

// TestMapChatUpdateToRunEvent is the mapping table of
// dev-docs/design/run-event-log.md, one row per ledger shape the writers
// produce today.
func TestMapChatUpdateToRunEvent(t *testing.T) {
	t.Parallel()
	const (
		ws   = reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_WORKFLOW_STATUS
		node = reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION
		appr = reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_APPROVAL
		q    = reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_QUESTION
		tool = reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_TOOL_CALL
		errU = reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_ERROR
	)
	refused := func(reason string) string {
		msg := chatmarkers.Wrap(chatmarkers.KindOrgPolicyRefused, reason, "Your organization's policy refused this run.")
		b, _ := json.Marshal(map[string]any{"id": "err-1", "error_message": msg, "workflow_id": "wf-child", "thread": "th"})
		return string(b)
	}
	cases := []struct {
		name     string
		typ      reliantv1.ChatUpdateType
		entity   string
		data     string
		want     core.RunLogEventType // "" = no event
		wf       string
		rootRun  bool
		payloads map[string]any // a subset the payload must hold
	}{
		{name: "root started", typ: ws, data: `{"workflow_id":"wf","workflow_name":"builtin://chat","status":"started","parent_workflow_id":""}`,
			want: core.RunLogRunStarted, wf: "wf", rootRun: true, payloads: map[string]any{"workflow_name": "builtin://chat"}},
		{name: "root resumed", typ: ws, data: `{"workflow_id":"wf","status":"started","parent_workflow_id":"","resumed":true}`,
			want: core.RunLogRunResumed, wf: "wf", rootRun: true},
		{name: "root paused", typ: ws, data: `{"workflow_id":"wf","status":"paused","parent_workflow_id":""}`,
			want: core.RunLogRunPaused, wf: "wf", rootRun: true},
		{name: "root completed", typ: ws, data: `{"workflow_id":"wf","status":"completed","parent_workflow_id":"","outcome":"success"}`,
			want: core.RunLogRunCompleted, wf: "wf", rootRun: true, payloads: map[string]any{"outcome": "success"}},
		{name: "root completed into failure", typ: ws, data: `{"workflow_id":"wf","status":"completed","parent_workflow_id":"","outcome":"failure"}`,
			want: core.RunLogRunFailed, wf: "wf", rootRun: true},
		{name: "root failed", typ: ws, data: `{"workflow_id":"wf","status":"failed","parent_workflow_id":""}`,
			want: core.RunLogRunFailed, wf: "wf", rootRun: true},
		{name: "root cancelled", typ: ws, data: `{"workflow_id":"wf","status":"cancelled","parent_workflow_id":""}`,
			want: core.RunLogRunCanceled, wf: "wf", rootRun: true},
		{name: "child status is no run event", typ: ws, data: `{"workflow_id":"c","status":"completed","parent_workflow_id":"wf"}`},
		{name: "unknown status", typ: ws, data: `{"workflow_id":"wf","status":"thinking","parent_workflow_id":""}`},
		{name: "bad json", typ: ws, data: `{`},

		{name: "node running", typ: node, entity: "wf:plan", data: `{"node_id":"plan","node_type":"agent","status":2,"workflow_id":"wf"}`,
			want: core.RunLogNodeStarted, wf: "wf", payloads: map[string]any{"node_id": "plan", "status": "running"}},
		{name: "node completed", typ: node, data: `{"node_id":"plan","status":3,"workflow_id":"wf","duration_ms":12}`,
			want: core.RunLogNodeCompleted, wf: "wf", payloads: map[string]any{"status": "completed", "duration_ms": float64(12)}},
		{name: "node skipped", typ: node, data: `{"node_id":"plan","status":6,"workflow_id":"wf"}`,
			want: core.RunLogNodeCompleted, wf: "wf", payloads: map[string]any{"status": "skipped", "skipped": true}},
		{name: "node failed", typ: node, data: `{"node_id":"plan","status":4,"workflow_id":"wf","error_message":"boom"}`,
			want: core.RunLogNodeFailed, wf: "wf", payloads: map[string]any{"error_message": "boom"}},
		{name: "node cancelled", typ: node, data: `{"node_id":"plan","status":5,"workflow_id":"wf"}`,
			want: core.RunLogNodeFailed, wf: "wf", payloads: map[string]any{"status": "cancelled"}},
		{name: "node workflow from entity", typ: node, entity: "wf-e:plan", data: `{"node_id":"plan","status":2}`,
			want: core.RunLogNodeStarted, wf: "wf-e"},
		{name: "node pending", typ: node, data: `{"node_id":"plan","status":1,"workflow_id":"wf"}`},

		{name: "approval pending", typ: appr, data: `{"id":"ap","approval_type":"tool_call","status":"pending","title":"t","workflow_id":"c"}`,
			want: core.RunLogApprovalRequested, wf: "c", payloads: map[string]any{"approval_id": "ap", "approval_type": "tool_call"}},
		{name: "approval approved, numeric type", typ: appr, data: `{"id":"ap","approval_type":1,"status":"approved"}`,
			want: core.RunLogApprovalDecided, payloads: map[string]any{"status": "approved", "approval_type": float64(1)}},
		{name: "approval expired", typ: appr, data: `{"id":"ap","status":"expired"}`, want: core.RunLogApprovalDecided},
		{name: "approval denied", typ: appr, data: `{"id":"ap","status":"denied"}`, want: core.RunLogApprovalDecided},
		{name: "approval decided by an Engine end user", typ: appr,
			data: `{"id":"ap","status":"approved","decided_by":{"kind":"end_user","end_user_id":"eu-1","via_app_user_id":"svc-1"}}`,
			want: core.RunLogApprovalDecided, payloads: map[string]any{"decided_by": map[string]any{
				"kind": "end_user", "end_user_id": "eu-1", "via_app_user_id": "svc-1"}}},

		{name: "question pending", typ: q, data: `{"question_id":"q1","workflow_id":"wf","thread_id":"th","step_id":"ask","status":"pending"}`,
			want: core.RunLogQuestionAsked, wf: "wf", payloads: map[string]any{"question_id": "q1", "node_id": "ask"}},
		{name: "question resolved", typ: q, data: `{"question_id":"q1","workflow_id":"wf","status":"resolved"}`,
			want: core.RunLogQuestionAnswered, wf: "wf"},
		{name: "question withdrawn", typ: q, data: `{"question_id":"q1","status":"resolved","withdrawn_reason":"moot"}`,
			want: core.RunLogQuestionAnswered, payloads: map[string]any{"withdrawn_reason": "moot"}},

		{name: "tool executing", typ: tool, data: `{"update_type":4,"tool_call_id":"toolu_1","tool_name":"shell","status":"executing"}`,
			want: core.RunLogToolCalled, payloads: map[string]any{"tool_call_id": "toolu_1", "tool_name": "shell"}},
		{name: "integration tool executing names its connection", typ: tool, data: `{"update_type":4,"tool_call_id":"toolu_2","tool_name":"github__user_get","status":"executing","connection_id":"conn_org_1"}`,
			want: core.RunLogToolCalled, payloads: map[string]any{"tool_call_id": "toolu_2", "connection_id": "conn_org_1"}},
		{name: "tool completed is no event", typ: tool, data: `{"tool_call_id":"toolu_1","tool_name":"shell","status":"completed"}`},
		{name: "tool pending is no event", typ: tool, data: `{"tool_call_id":"toolu_1","tool_name":"shell","status":"pending"}`},

		{name: "member spend cap", typ: errU, data: refused(orgpolicy.ReasonMemberSpendCapReached),
			want: core.RunLogBudgetExceeded, wf: "wf-child", payloads: map[string]any{"reason": "member_spend_cap_reached"}},
		{name: "org spend cap", typ: errU, data: refused(orgpolicy.ReasonOrgSpendCapReached),
			want: core.RunLogBudgetExceeded, wf: "wf-child"},
		{name: "another policy refusal", typ: errU, data: refused("provider_not_allowed")},
		{name: "plain error", typ: errU, data: `{"error_message":"boom","workflow_id":"wf"}`},

		{name: "message via the generic path", typ: reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE, data: `{"role":2}`},
		{name: "thread", typ: reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_THREAD, data: `{"workflow_id":"wf"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := mapChatUpdateToRunEvent(tc.typ, tc.entity, tc.data)
			if tc.want == "" {
				if ok {
					t.Fatalf("mapped to %s, want no event", got.typ)
				}
				return
			}
			if !ok {
				t.Fatalf("no event, want %s", tc.want)
			}
			if got.typ != tc.want || got.workflowID != tc.wf || got.rootRun != tc.rootRun {
				t.Fatalf("got (%s, wf %q, root %v), want (%s, wf %q, root %v)", got.typ, got.workflowID, got.rootRun, tc.want, tc.wf, tc.rootRun)
			}
			// Through JSON, as the payload is stored.
			b, err := json.Marshal(got.payload)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(b, &payload); err != nil {
				t.Fatal(err)
			}
			for k, v := range tc.payloads {
				if !reflect.DeepEqual(payload[k], v) {
					t.Errorf("payload[%q] = %#v, want %#v (payload %s)", k, payload[k], v, b)
				}
			}
		})
	}
}

// The budget reasons are orgpolicy's, which store cannot import.
func TestBudgetReasonsAreOrgPolicys(t *testing.T) {
	t.Parallel()
	if budgetMemberSpendCapReached != orgpolicy.ReasonMemberSpendCapReached || budgetOrgSpendCapReached != orgpolicy.ReasonOrgSpendCapReached {
		t.Fatal("the budget.exceeded reasons drifted from orgpolicy's spend-cap reasons")
	}
}
