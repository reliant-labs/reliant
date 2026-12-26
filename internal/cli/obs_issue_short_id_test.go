package cli

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
)

const shortIssueFull = "5cac61f9-288d-4431-92be-702a8eceed39"

// shortIDVerbs is every `obs issue` verb that takes an issue id, with its
// arguments around the id (`obs issue` itself is "").
var shortIDVerbs = map[string]func(id string) []string{
	"":          func(id string) []string { return []string{"issue", id, "prod", "--events", "1", "--json"} },
	"resolve":   func(id string) []string { return []string{"issue", "resolve", id, "prod", "--in", "next", "--json"} },
	"ignore":    func(id string) []string { return []string{"issue", "ignore", id, "prod", "--until", "72h", "--json"} },
	"unresolve": func(id string) []string { return []string{"issue", "unresolve", id, "prod", "--json"} },
	"comment": func(id string) []string {
		return []string{"issue", "comment", id, "fixed by forge#1", "prod", "--json"}
	},
	"edit-comment": func(id string) []string {
		return []string{"issue", "edit-comment", id, "cm9", "fixed by forge#2", "prod", "--json"}
	},
	"delete-comment": func(id string) []string { return []string{"issue", "delete-comment", id, "cm9", "prod", "--json"} },
	"assign":         func(id string) []string { return []string{"issue", "assign", id, "me", "prod", "--json"} },
}

// shortIDCaller is a control plane holding one issue, shortIssueFull, that
// answers every issue procedure about it.
func shortIDCaller() *fakeCloudCaller {
	issue := strings.Replace(discussedIssueJSON, `"id":"ISS-7f3a"`, `"id":"`+shortIssueFull+`"`, 1)
	return &fakeCloudCaller{replies: map[string]string{
		cloudList:     `{"issues":[` + issue + `]}`,
		cloudIssue:    `{"issue":` + issue + `}`,
		cloudEvents:   `{}`,
		cloudTimeline: `{"issueId":"` + shortIssueFull + `","entries":[]}`,
		cloudUpdate:   `{"issue":` + strings.Replace(issue, `"status":"ISSUE_STATUS_REGRESSED"`, `"status":"ISSUE_STATUS_RESOLVED"`, 1) + `}`,
		cloudComment:  strings.Replace(commentReply, "ISS-7f3a", shortIssueFull, 1),
		cloudEditCmt:  strings.Replace(commentReply, "ISS-7f3a", shortIssueFull, 1),
		cloudDelCmt:   `{}`,
		cloudAssign:   `{"issue":` + issue + `}`,
	},
		// The control plane knows issues by their full id only.
		refuse: func(procedure, body string) error {
			if procedure != cloudList && !strings.Contains(body, `"issueId":"`+shortIssueFull+`"`) {
				return &cloud.Error{Code: cloud.CodeNotFound, Message: "issue not found"}
			}
			return nil
		},
	}
}

// Every verb of the `obs issue` tree that takes an issue id is in
// shortIDVerbs, so a new one cannot skip the short-id tests below.
func TestObsIssueShortIDVerbsCoverTheCommandTree(t *testing.T) {
	for _, sub := range newObsIssueCmd().Commands() {
		if strings.HasPrefix(sub.Use, sub.Name()+" <id>") {
			if _, ok := shortIDVerbs[sub.Name()]; !ok {
				t.Errorf("obs issue %s takes an issue id but is not in shortIDVerbs", sub.Name())
			}
		}
	}
}

// `forge obs issue comment 5cac61f9 "..." prod` (report 958c0565): each verb
// resolves the 8-character id `obs issues` and a bug report show, asks the
// control plane by the full id only, and names the issue in full.
func TestObsIssueVerbsResolveAShortID(t *testing.T) {
	noSuspects(t)
	for verb, args := range shortIDVerbs {
		t.Run("verb="+verb, func(t *testing.T) {
			fc := shortIDCaller()
			out, _, err := obsRunCloud(t, fc, args("5cac61f9")...)
			if err != nil {
				t.Fatalf("obs issue %s 5cac61f9: %v\n%s", verb, err, out)
			}
			listed := false
			for _, c := range fc.calls {
				listed = listed || c.procedure == cloudList
			}
			if !listed {
				t.Error("the short id was never resolved")
			}
			if id := decode(t, out)["issue"].(map[string]any)["id"]; id != shortIssueFull {
				t.Errorf("document issue.id = %v, want %s", id, shortIssueFull)
			}
		})
	}
}

// A full id is sent as it is: no list is read to resolve it.
func TestObsIssueVerbsSendAFullIDWithoutALookup(t *testing.T) {
	noSuspects(t)
	for verb, args := range shortIDVerbs {
		t.Run("verb="+verb, func(t *testing.T) {
			fc := shortIDCaller()
			if out, _, err := obsRunCloud(t, fc, args(shortIssueFull)...); err != nil {
				t.Fatalf("obs issue %s <full id>: %v\n%s", verb, err, out)
			}
			for _, c := range fc.calls {
				if c.procedure == cloudList {
					t.Errorf("obs issue %s listed issues to resolve a full id", verb)
				}
			}
		})
	}
}

// A server-known short id must work even when listing issues is unavailable.
func TestObsIssueVerbsSendAKnownShortIDWithoutALookup(t *testing.T) {
	noSuspects(t)
	for verb, args := range shortIDVerbs {
		t.Run("verb="+verb, func(t *testing.T) {
			fc := shortIDCaller()
			fc.refuse = func(procedure, body string) error {
				if procedure == cloudList {
					return &cloud.Error{Code: "resource_exhausted", Message: "query quota exhausted"}
				}
				return nil
			}
			out, _, err := obsRunCloud(t, fc, args("5cac61f9")...)
			if err != nil {
				t.Fatalf("obs issue %s <known short id>: %v\n%s", verb, err, out)
			}
			for _, c := range fc.calls {
				if c.procedure == cloudList {
					t.Errorf("obs issue %s listed issues for a server-known short id", verb)
				}
			}
			want := shortIssueFull
			if verb == "delete-comment" {
				// Delete has no response document; use the successful request id.
				want = "5cac61f9"
			}
			if id := decode(t, out)["issue"].(map[string]any)["id"]; id != want {
				t.Errorf("document issue.id = %v, want %s", id, want)
			}
		})
	}
}

// An unknown or ambiguous short id is refused by every verb in the words
// `obs issue` uses, exit 1, and nothing is written.
func TestObsIssueVerbsRefuseAnUnknownOrAmbiguousShortID(t *testing.T) {
	noSuspects(t)
	for _, tc := range []struct{ id, want string }{
		{"deadbeef", "has an id starting with \"deadbeef\""},
		{"5cac", "give more of the id"},
	} {
		for verb, args := range shortIDVerbs {
			t.Run(tc.id+"/verb="+verb, func(t *testing.T) {
				fc := shortIDCaller()
				other := strings.Replace(discussedIssueJSON, `"id":"ISS-7f3a"`, `"id":"5cac0000-0000-4000-8000-000000000000"`, 1)
				fc.replies[cloudList] = strings.Replace(fc.replies[cloudList], `]}`, `,`+other+`]}`, 1)
				out, _, err := obsRunCloud(t, fc, args(tc.id)...)
				if exitCodeForError(err) != 1 || !strings.Contains(decode(t, out)["error"].(string), tc.want) {
					t.Fatalf("obs issue %s %s: exit %d, %s; want exit 1 containing %q", verb, tc.id, exitCodeForError(err), out, tc.want)
				}
				for _, c := range fc.calls {
					if strings.Contains(c.body, shortIssueFull) {
						t.Errorf("obs issue %s reached %s after a refusal", verb, c.procedure)
					}
				}
			})
		}
	}
}
