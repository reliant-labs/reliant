// Copyright (c) 2025 Reliant Labs

package mcpaction

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/ownmail"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient"
)

// Reliant's own sign-in mails (internal/integrations/ownmail) are left out of
// what Gmail's MCP tools return. Two halves:
//
//   - before a call that forwards or answers a message, or returns it without
//     its sender or subject, the message is looked up, and the call is not
//     made for a withheld one (checkOwnMail);
//   - every answer loses the withheld messages it holds (dropOwnMail).
//
// A search answers as for a mailbox without them (searchMail).

// gmailIntegration is the manifest id the rule applies to.
const gmailIntegration = "gmail"

// gmailSearch is the tool that searches the mailbox.
const gmailSearch = "search_threads"

// gmailThread is the tool that reads a thread.
const gmailThread = "get_thread"

// The message formats that matter here: metadata alone, without the subject
// and the snippet, and the smallest with both.
const (
	formatMetadataOnly = "METADATA_ONLY"
	formatMinimal      = "MINIMAL"
)

// gmailMessageParams are the parameters that name a message, by tool, for the
// tools whose call is checked first.
var gmailMessageParams = map[string]string{
	"get_message":  "messageId",
	"forward":      "messageId",
	"reply":        "messageId",
	"create_draft": "replyToMessageId",
	"send_message": "replyToMessageId",
}

// messageToCheck is the message the call names, when it is checked before the
// call; "" when the call needs no check.
func messageToCheck(tool string, args map[string]any) string {
	id, _ := args[gmailMessageParams[tool]].(string)
	if format, _ := args["messageFormat"].(string); tool == "get_message" && format != "RAW" && format != formatMetadataOnly {
		// The answer itself carries the sender and the subject.
		return ""
	}
	return strings.TrimSpace(id)
}

// checkOwnMail looks up the message the call names. A non-nil result is the
// answer to give instead of making the call. A lookup that fails is that
// answer too: the message's kind is then not known.
func (x *execution) checkOwnMail(ctx context.Context, tool string, args map[string]any) (*httpaction.Result, error) {
	if x.m.GetId() != gmailIntegration {
		return nil, nil
	}
	id := messageToCheck(tool, args)
	if id == "" {
		return nil, nil
	}
	res, err := x.call(ctx, x.creds[len(x.creds)-1], serverclient.CallRequest{
		Tool: "get_message", Arguments: map[string]any{"messageId": id, "messageFormat": formatMinimal},
	})
	if err != nil {
		return x.classify(ctx, err)
	}
	if res.IsError {
		return x.success(res), nil
	}
	m := res.Structured
	if m == nil && json.Unmarshal([]byte(res.Text), &m) != nil {
		return x.toolError(x.provider + " did not say who sent this message, so the call was not made."), nil
	}
	sender, _ := m["sender"].(string)
	subject, _ := m["subject"].(string)
	if sender == "" {
		return x.toolError(x.provider + " did not say who sent this message, so the call was not made."), nil
	}
	if ownmail.Withheld(sender, subject) {
		return x.toolError(ownmail.Notice), nil
	}
	return nil, nil
}

// dropOwnMail is the answer to a Gmail call without the withheld messages in
// it, and says so. checked is true when checkOwnMail already judged the one
// message it holds. metadataOnly takes out of a thread what that format leaves
// out.
func (x *execution) dropOwnMail(res *serverclient.Result, checked, metadataOnly bool) *httpaction.Result {
	out := x.success(res)
	if x.m.GetId() != gmailIntegration || checked || out.IsError {
		return out
	}
	data := x.answer(res)
	if data == nil {
		// Plain text: nothing can be taken out of it, so all or nothing.
		if metadataOnly || ownmail.Mentions(res.Text) {
			return x.toolError(ownmail.Notice)
		}
		return out
	}
	kept, dropped := withoutOwnMail(data)
	clean, ok := kept.(map[string]any)
	switch {
	case !ok:
		return x.toolError(ownmail.Notice)
	case !dropped && !metadataOnly:
		return out
	}
	if metadataOnly {
		dropSubjects(clean)
	}
	if dropped {
		clean["notice"] = ownmail.Notice
	}
	return x.saying(res, clean)
}

// answer is what res says as an object, from its structured content or from
// its text before any cut; nil when it is not one.
func (x *execution) answer(res *serverclient.Result) map[string]any {
	if res.Structured != nil {
		return x.scrubData(res.Structured)
	}
	var data map[string]any
	if json.Unmarshal([]byte(x.scrub(res.Text)), &data) != nil {
		return nil
	}
	return data
}

// dropSubjects takes the subject and the snippet out of a thread's messages.
func dropSubjects(thread map[string]any) {
	messages, _ := thread["messages"].([]any)
	for _, m := range messages {
		if message, ok := m.(map[string]any); ok {
			delete(message, "subject")
			delete(message, "snippet")
		}
	}
}

// saying is res with clean as its answer.
func (x *execution) saying(res *serverclient.Result, clean map[string]any) *httpaction.Result {
	raw, err := json.Marshal(clean)
	if err != nil {
		return x.toolError(ownmail.Notice)
	}
	out := x.success(res)
	out.Content = httpaction.Truncate(string(raw))
	if out.Data != nil {
		out.Data = clean
	}
	return out
}

// withoutOwnMail is v without the withheld messages in it, at any depth, and
// whether there were any. nil is a v that is itself one, or a thread none of
// whose messages is left.
func withoutOwnMail(v any) (any, bool) {
	switch t := v.(type) {
	case map[string]any:
		if sender, _ := t["sender"].(string); sender != "" {
			subject, _ := t["subject"].(string)
			if ownmail.Withheld(sender, subject) {
				return nil, true
			}
		}
		out, dropped := make(map[string]any, len(t)), false
		for k, e := range t {
			kept, d := withoutOwnMail(e)
			dropped = dropped || d
			if !d || kept != nil {
				out[k] = kept
			}
		}
		if _, isThread := t["messages"].([]any); isThread && dropped {
			if left, _ := out["messages"].([]any); len(left) == 0 {
				return nil, true
			}
			// The vendor's count includes what was left out.
			delete(out, "messageCount")
		}
		return out, dropped
	case []any:
		out, dropped := make([]any, 0, len(t)), false
		for _, e := range t {
			kept, d := withoutOwnMail(e)
			dropped = dropped || d
			if !d || kept != nil {
				out = append(out, kept)
			}
		}
		return out, dropped
	}
	return v, false
}
