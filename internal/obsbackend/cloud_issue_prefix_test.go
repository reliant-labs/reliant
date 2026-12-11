package obsbackend

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

const fullIssueID = "484169c0-ab61-4c24-baf4-889e8d3e3046"

// prefixIssuesCP serves GetIssue for full ids only, as the control plane
// does, and lists the env's issues.
type prefixIssuesCP struct {
	ids  []string
	gets []string
	// endless answers every ListIssues page with a next token, as an env
	// with more issues than the scan reads.
	endless bool
	// sources maps an issue source to its issues' ids. Nil is a control
	// plane that predates sources: every list answers the error issues.
	sources map[string][]string
	// lists records each ListIssues request's time range; served the issue
	// id of every other issue call answered (not refused NotFound).
	lists  []wireTimeRange
	served []string
}

func (p *prefixIssuesCP) known(id string) bool {
	all := append([]string(nil), p.ids...)
	for _, ids := range p.sources {
		all = append(all, ids...)
	}
	for _, k := range all {
		if k == id {
			return true
		}
	}
	return false
}

func (p *prefixIssuesCP) Call(_ context.Context, proc string, req, out any) error {
	switch {
	case strings.HasSuffix(proc, "/GetIssue"):
		b, _ := json.Marshal(req)
		var in struct {
			IssueID string `json:"issueId"`
		}
		_ = json.Unmarshal(b, &in)
		p.gets = append(p.gets, in.IssueID)
		if p.known(in.IssueID) {
			p.served = append(p.served, in.IssueID)
			return json.Unmarshal([]byte(`{"issue":{"id":"`+in.IssueID+`","envId":"env-1","status":"ISSUE_STATUS_NEW"}}`), out)
		}
		return &cloud.Error{Code: cloud.CodeNotFound, Message: "issue not found"}
	case strings.HasSuffix(proc, "/ListIssues"):
		b, _ := json.Marshal(req)
		var in struct {
			Source string `json:"source"`
			Scope  struct {
				TimeRange wireTimeRange `json:"timeRange"`
			} `json:"scope"`
		}
		_ = json.Unmarshal(b, &in)
		p.lists = append(p.lists, in.Scope.TimeRange)
		ids, source := p.ids, ""
		if in.Source != "" && p.sources != nil {
			ids, source = p.sources[in.Source], in.Source
		}
		var rows []string
		for _, id := range ids {
			rows = append(rows, `{"id":"`+id+`","envId":"env-1","source":"`+source+`"}`)
		}
		next := ""
		if p.endless {
			next = "more"
		}
		return json.Unmarshal([]byte(`{"issues":[`+strings.Join(rows, ",")+`],"nextPageToken":"`+next+`"}`), out)
	case strings.HasSuffix(proc, "/ListIssueEvents"), strings.HasSuffix(proc, "/ListIssueTimeline"), strings.HasSuffix(proc, "/AddIssueComment"),
		strings.HasSuffix(proc, "/UpdateIssueComment"), strings.HasSuffix(proc, "/DeleteIssueComment"),
		strings.HasSuffix(proc, "/UpdateIssueStatus"), strings.HasSuffix(proc, "/AssignIssue"):
		b, _ := json.Marshal(req)
		var in struct {
			IssueID string `json:"issueId"`
		}
		_ = json.Unmarshal(b, &in)
		if !p.known(in.IssueID) {
			return &cloud.Error{Code: cloud.CodeNotFound, Message: "issue not found"}
		}
		p.served = append(p.served, in.IssueID)
		return json.Unmarshal([]byte(`{"issue":{"id":"`+in.IssueID+`","envId":"env-1","status":"ISSUE_STATUS_RESOLVED"},"comment":{"id":"cm1","issueId":"`+in.IssueID+`"}}`), out)
	}
	return &cloud.Error{Code: cloud.CodeUnimplemented, Message: proc}
}

// commentNotFoundCP models a committed mutation whose response was lost.
// Even NotFound on that response must never cause a second write.
type commentNotFoundCP struct {
	prefixIssuesCP
	writes []string
}

func (p *commentNotFoundCP) Call(ctx context.Context, proc string, req, out any) error {
	switch proc {
	case procAddIssueComment, procUpdateIssueComment, procDeleteIssueComment:
		b, _ := json.Marshal(req)
		var in struct {
			IssueID string `json:"issueId"`
		}
		_ = json.Unmarshal(b, &in)
		p.writes = append(p.writes, in.IssueID)
		return &cloud.Error{Code: cloud.CodeNotFound, Message: "response lost after commit"}
	default:
		return p.prefixIssuesCP.Call(ctx, proc, req, out)
	}
}

func TestCloudCommentMutationsResolveBeforeWritingAndNeverRetry(t *testing.T) {
	for _, id := range []string{"484169c0", fullIssueID} {
		for _, name := range []string{"AddIssueComment", "UpdateIssueComment", "DeleteIssueComment"} {
			t.Run(id+"/"+name, func(t *testing.T) {
				cp := &commentNotFoundCP{prefixIssuesCP: prefixIssuesCP{ids: []string{fullIssueID}}}
				c := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp}
				err := issueIDCalls(id)[name](context.Background(), c)
				if !isCloudNotFound(err) {
					t.Fatalf("mutation error = %v, want the original NotFound", err)
				}
				if len(cp.writes) != 1 || cp.writes[0] != fullIssueID {
					t.Fatalf("writes = %v, want exactly one write with the resolved id", cp.writes)
				}
				if len(cp.gets) == 0 || cp.gets[len(cp.gets)-1] != fullIssueID {
					t.Errorf("state reads = %v, want a full-id read before writing", cp.gets)
				}
			})
		}
	}
}

func TestCloudDeleteCommentReturnsResolvedID(t *testing.T) {
	cp := &prefixIssuesCP{ids: []string{fullIssueID}}
	c := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp}
	id, err := c.DeleteIssueCommentWithID(context.Background(), DeleteIssueCommentRequest{ID: "484169c0", CommentID: "cm1"})
	if err != nil || id != fullIssueID {
		t.Fatalf("delete = %q, %v; want the resolved id", id, err)
	}
}

func prefixNarrow() Narrow {
	to := time.Date(2026, 11, 25, 18, 0, 0, 0, time.UTC)
	return Narrow{Range: Range{From: to.Add(-72 * time.Hour), To: to}}
}

// `forge obs issue 484169c0 prod`: the 8-character id a table shows resolves
// to the one issue it prefixes (obs d42c4b4c).
func TestCloudGetIssueResolvesAUniquePrefix(t *testing.T) {
	cp := &prefixIssuesCP{ids: []string{fullIssueID, "99999999-0000-4000-8000-000000000000"}}
	res, err := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp}.GetIssue(context.Background(), GetIssueRequest{Narrow: prefixNarrow(), ID: "484169c0"})
	if err != nil || res.Issue.ID != fullIssueID {
		t.Fatalf("GetIssue(prefix) = %+v, %v; want the full issue", res.Issue, err)
	}
	if got := cp.gets[len(cp.gets)-1]; got != fullIssueID {
		t.Errorf("last GetIssue asked for %q, want the full id", got)
	}
}

// `forge obs issue c40fad01 prod` for a bug report: the issues of a source are
// never in the errors' list, so a short id is resolved against the
// bug-report sources too, and an ambiguity across sources is still refused.
func TestCloudGetIssueResolvesABugReportPrefix(t *testing.T) {
	const report = "c40fad01-a80e-4828-a6c8-db3a22d1dadf"
	cp := &prefixIssuesCP{ids: []string{fullIssueID}, sources: map[string][]string{"forge_cli_report": {report}}}
	res, err := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp}.GetIssue(context.Background(), GetIssueRequest{Narrow: prefixNarrow(), ID: "c40fad01"})
	if err != nil || res.Issue.ID != report {
		t.Fatalf("GetIssue(bug-report prefix) = %+v, %v; want the report's issue", res.Issue, err)
	}
	cp = &prefixIssuesCP{ids: []string{fullIssueID}, sources: map[string][]string{"llm_bug_report": {"48416900-0000-4000-8000-000000000000"}}}
	_, err = Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp}.GetIssue(context.Background(), GetIssueRequest{Narrow: prefixNarrow(), ID: "4841"})
	if err == nil || !strings.Contains(err.Error(), "give more of the id") {
		t.Fatalf("an ambiguity across sources = %v, want a refusal", err)
	}
}

func TestCloudGetIssuePrefixRefusals(t *testing.T) {
	cases := map[string]struct {
		ids  []string
		id   string
		want string
	}{
		"no match":         {[]string{fullIssueID}, "deadbeef", "use the full id from `forge obs issues prod`"},
		"ambiguous prefix": {[]string{fullIssueID, "48416900-0000-4000-8000-000000000000"}, "4841", "give more of the id"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: &prefixIssuesCP{ids: tc.ids}}.GetIssue(context.Background(), GetIssueRequest{Narrow: prefixNarrow(), ID: tc.id})
			if err == nil || !strings.Contains(err.Error(), tc.want) || exitOf(err) != ExitWrong {
				t.Fatalf("err = %v, want a refusal containing %q", err, tc.want)
			}
		})
	}
	// A scan that hits its page cap with issues unread proves no uniqueness:
	// one match so far is refused, not resolved.
	_, err := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: &prefixIssuesCP{ids: []string{fullIssueID}, endless: true}}.GetIssue(context.Background(), GetIssueRequest{Narrow: prefixNarrow(), ID: "484169c0"})
	if err == nil || !strings.Contains(err.Error(), "could not be resolved to exactly one") || exitOf(err) != ExitWrong {
		t.Errorf("capped scan = %v, want a refusal", err)
	}
	// A full id that is not found stays the control plane's NotFound.
	_, err = Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: &prefixIssuesCP{}}.GetIssue(context.Background(), GetIssueRequest{Narrow: prefixNarrow(), ID: fullIssueID})
	if !isCloudNotFound(err) {
		t.Errorf("full-id miss = %v, want the NotFound unchanged", err)
	}
}

// issueIDCalls is one call of every Cloud method that takes an issue id, made
// with id: `obs issue` and each of its triage and discussion verbs.
func issueIDCalls(id string) map[string]func(context.Context, Cloud) error {
	return map[string]func(context.Context, Cloud) error{
		"GetIssue": func(ctx context.Context, c Cloud) error {
			_, err := c.GetIssue(ctx, GetIssueRequest{Narrow: prefixNarrow(), ID: id})
			return err
		},
		"ListIssueEvents": func(ctx context.Context, c Cloud) error {
			_, err := c.ListIssueEvents(ctx, ListIssueEventsRequest{Narrow: prefixNarrow(), ID: id, Limit: 5})
			return err
		},
		"ListIssueTimeline": func(ctx context.Context, c Cloud) error {
			_, err := c.ListIssueTimeline(ctx, ListIssueTimelineRequest{ID: id, Limit: 5})
			return err
		},
		"UpdateIssueStatus": func(ctx context.Context, c Cloud) error {
			_, err := c.UpdateIssueStatus(ctx, UpdateIssueStatusRequest{ID: id, Status: IssueResolved, ResolveIn: ResolveNextRelease})
			return err
		},
		"AddIssueComment": func(ctx context.Context, c Cloud) error {
			_, err := c.AddIssueComment(ctx, AddIssueCommentRequest{ID: id, Body: "fixed by #1"})
			return err
		},
		"UpdateIssueComment": func(ctx context.Context, c Cloud) error {
			_, err := c.UpdateIssueComment(ctx, UpdateIssueCommentRequest{ID: id, CommentID: "cm1", Body: "fixed by #2"})
			return err
		},
		"DeleteIssueComment": func(ctx context.Context, c Cloud) error {
			return c.DeleteIssueComment(ctx, DeleteIssueCommentRequest{ID: id, CommentID: "cm1"})
		},
		"AssignIssue": func(ctx context.Context, c Cloud) error {
			_, err := c.AssignIssue(ctx, AssignIssueRequest{ID: id, Assignee: "me"})
			return err
		},
	}
}

// `forge obs issue comment 5cac61f9 "..." prod` (report 958c0565): every
// method that takes an issue id resolves a short one through the resolver
// `obs issue` uses, a bug report's included, and asks the control plane by
// the full id alone.
func TestCloudIssueVerbsResolveAShortID(t *testing.T) {
	const report = "5cac61f9-288d-4431-92be-702a8eceed39"
	for name, call := range issueIDCalls("5cac61f9") {
		t.Run(name, func(t *testing.T) {
			cp := &prefixIssuesCP{ids: []string{fullIssueID}, sources: map[string][]string{"llm_bug_report": {report}}}
			if err := call(context.Background(), Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp}); err != nil {
				t.Fatalf("%s(short id) = %v", name, err)
			}
			if len(cp.lists) == 0 {
				t.Fatalf("%s never resolved the short id", name)
			}
			if len(cp.served) == 0 {
				t.Fatalf("%s reached no issue procedure", name)
			}
			for _, id := range cp.served {
				if id != report {
					t.Errorf("%s was served for %q, want the full id %s", name, id, report)
				}
			}
		})
	}
}

// An id the control plane knows is sent as it is, a short-looking one
// included: resolving it would spend list reads (and obs query quota) on
// nothing.
func TestCloudIssueVerbsSendAFullIDUnresolved(t *testing.T) {
	for name, call := range issueIDCalls(fullIssueID) {
		t.Run(name, func(t *testing.T) {
			cp := &prefixIssuesCP{ids: []string{fullIssueID}}
			if err := call(context.Background(), Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp}); err != nil {
				t.Fatalf("%s(full id) = %v", name, err)
			}
			if len(cp.lists) != 0 {
				t.Errorf("%s listed issues %d times for a full id", name, len(cp.lists))
			}
		})
	}
	for name, call := range issueIDCalls("7f55") {
		cp := &prefixIssuesCP{ids: []string{"7f55"}}
		if err := call(context.Background(), Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp}); err != nil || len(cp.lists) != 0 {
			t.Errorf("%s(a known short id) = %v after %d lists, want it served with none", name, err, len(cp.lists))
		}
	}
}

// The verbs refuse what `obs issue` refuses, with the same words, and write
// nothing: an unknown prefix, and an ambiguous one.
func TestCloudIssueVerbsRefuseAnUnknownOrAmbiguousPrefix(t *testing.T) {
	for _, tc := range []struct {
		id, want string
	}{
		{"deadbeef", "use the full id from `forge obs issues prod`"},
		{"4841", "give more of the id"},
	} {
		for name, call := range issueIDCalls(tc.id) {
			t.Run(tc.id+"/"+name, func(t *testing.T) {
				cp := &prefixIssuesCP{ids: []string{fullIssueID, "48416900-0000-4000-8000-000000000000"}}
				err := call(context.Background(), Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp})
				if err == nil || !strings.Contains(err.Error(), tc.want) || exitOf(err) != ExitWrong {
					t.Fatalf("%s(%s) = %v, want a refusal containing %q", name, tc.id, err, tc.want)
				}
				if len(cp.served) != 0 {
					t.Errorf("%s reached an issue after a refusal: %v", name, cp.served)
				}
			})
		}
	}
}

// A verb with no --since resolves in the 30 days before its clock, and its
// refusal does not tell the caller to widen a flag it does not have.
func TestResolveIssueIDWithoutARangeLooksBack30Days(t *testing.T) {
	now := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)
	cp := &prefixIssuesCP{ids: []string{fullIssueID}}
	c := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: cp}
	id, err := c.ResolveIssueID(context.Background(), "484169c0", Narrow{Now: now})
	if err != nil || id != fullIssueID {
		t.Fatalf("ResolveIssueID = %q, %v", id, err)
	}
	if r := cp.lists[0]; !r.Start.Equal(now.Add(-30*24*time.Hour)) || !r.End.Equal(now) {
		t.Errorf("listed %v-%v, want the 30 days before %v", r.Start, r.End, now)
	}
	_, err = c.ResolveIssueID(context.Background(), "deadbeef", Narrow{Now: now})
	if err == nil || !strings.Contains(err.Error(), "seen in the last 30 days") || strings.Contains(err.Error(), "--since") {
		t.Errorf("refusal = %v, want the 30-day range named and no --since", err)
	}
}
