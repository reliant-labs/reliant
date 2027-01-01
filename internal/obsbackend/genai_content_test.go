package obsbackend

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
)

func TestCloudGenAIContent(t *testing.T) {
	const id = "0af7651916cd43dd8448eb211c80319c"
	f := &fakeCaller{replies: map[string]string{procGetGenAIContent: `{"state":"GEN_AI_CONTENT_STATE_CAPTURED","truncated":true,"auditId":"aud-1",
		"items":[{"spanId":"m","timestamp":"2026-10-22T11:00:01Z","category":"input","kind":"message","key":"gen_ai.input.messages","role":"user","index":1,"body":"hi","truncated":true,"sha256":"abc"}]}`}}
	res, err := cloudWith(f).GenAIContent(context.Background(), GenAIContentRequest{Narrow: narrowC(), TraceID: id, SpanIDs: []string{"m", "t"}, Reason: "why"})
	if err != nil {
		t.Fatal(err)
	}
	if res.State != GenAIContentCaptured || !res.Truncated || res.AuditID != "aud-1" || len(res.Items) != 1 {
		t.Fatalf("result %+v", res)
	}
	if it := res.Items[0]; it.SpanID != "m" || it.Role != "user" || it.Index != 1 || it.Body != "hi" || !it.Truncated || it.SHA256 != "abc" || it.Key != "gen_ai.input.messages" {
		t.Errorf("item %+v", it)
	}
	req := f.reqs[procGetGenAIContent]
	if req["traceId"] != id || fmt.Sprint(req["spanIds"]) != "[m t]" || req["reason"] != "why" || fmt.Sprint(req["scope"].(map[string]any)["envIds"]) != "[env-1]" {
		t.Errorf("request %v", req)
	}

	for _, tc := range []struct {
		name  string
		reply string
		err   error
		want  GenAIContentState
	}{
		{name: "capture off", reply: `{"state":"GEN_AI_CONTENT_STATE_CAPTURE_OFF","items":[{"spanId":"m","body":"leak"}]}`, want: GenAIContentCaptureOff},
		{name: "not captured", reply: `{"state":"GEN_AI_CONTENT_STATE_NOT_CAPTURED"}`, want: GenAIContentNotCaptured},
		{name: "unknown state", reply: `{"state":"GEN_AI_CONTENT_STATE_LATER","items":[{"spanId":"m","body":"leak"}]}`, want: GenAIContentUnavailable},
		{name: "scope missing", err: &cloud.Error{HTTPStatus: 403, Code: cloud.CodePermissionDenied, Message: "requires the obs:content:read scope"}, want: GenAIContentNoPermission},
		{name: "older control plane", err: &cloud.Error{HTTPStatus: 404, Code: cloud.CodeUnimplemented}, want: GenAIContentUnavailable},
		{name: "transport", err: errors.New("connection refused"), want: GenAIContentUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeCaller{replies: map[string]string{procGetGenAIContent: tc.reply}, errs: map[string]error{procGetGenAIContent: tc.err}}
			res, err := cloudWith(f).GenAIContent(context.Background(), GenAIContentRequest{Narrow: narrowC(), TraceID: id})
			if err != nil {
				t.Fatal(err)
			}
			if res.State != tc.want || len(res.Items) != 0 {
				t.Errorf("got %+v, want state %s and no items", res, tc.want)
			}
		})
	}

	if res, _ := (Local{}).GenAIContent(context.Background(), GenAIContentRequest{TraceID: id}); res.State != GenAIContentNotCaptured {
		t.Errorf("local %+v", res)
	}
}
