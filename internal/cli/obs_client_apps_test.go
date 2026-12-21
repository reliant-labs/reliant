package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/suspect"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

var declaredApps = []obsbackend.ClientApp{
	{Name: "corewake-ios", Platform: "ios", AppID: "com.corewake.app"},
	{Name: "corewake-android", Platform: "android", AppID: "com.corewake.app"},
}

// obsRunCloudApps runs `forge obs <args>` against the fake control plane for
// an env that declares the apps.
func obsRunCloudApps(t *testing.T, fc obsbackend.Caller, apps []obsbackend.ClientApp, args ...string) (string, error) {
	t.Helper()
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	facts := issuesCloudFacts()
	facts.ClientApps = apps
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return facts, nil },
		Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
			return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: fc}, nil
		},
		Now:     func() time.Time { return obsNow },
		Release: cloudLiveRelease,
	}
	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// Two server-side issues from the control plane: the api's and the iOS app's.
var appAndServerIssues = `{"issues":[` + cloudIssueJSON + `,` +
	strings.NewReplacer(`"id":"ISS-7f3a"`, `"id":"ISS-a991"`, `"service":"api"`, `"service":"corewake-ios"`).Replace(cloudIssueJSON) + `]}`

func platformsOf(t *testing.T, out string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, i := range decode(t, out)["issues"].([]any) {
		m := i.(map[string]any)
		got[m["service"].(string)] = m["platform"].(string)
	}
	return got
}

// An issue of a declared app's service carries the app's platform; the
// backend's server platform stays on everything else.
func TestObsIssuesLabelsADeclaredAppsIssuesWithItsPlatform(t *testing.T) {
	fc := &fakeCloudCaller{replies: map[string]string{cloudList: appAndServerIssues}}
	out, err := obsRunCloudApps(t, fc, declaredApps, "issues", "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if got := platformsOf(t, out); got["corewake-ios"] != "ios" || got["api"] != "server" {
		t.Errorf("platforms = %v, want the app's ios and the api's server", got)
	}
}

// --platform ios asks the backend for the iOS apps' services, as server
// issues (the platform the backends group them under).
func TestObsIssuesPlatformIOSNarrowsToTheIOSApps(t *testing.T) {
	fc := &fakeCloudCaller{replies: map[string]string{cloudList: `{"issues":[` +
		strings.NewReplacer(`"service":"api"`, `"service":"corewake-ios"`).Replace(cloudIssueJSON) + `]}`}}
	out, err := obsRunCloudApps(t, fc, declaredApps, "issues", "prod", "--json", "--platform", "ios")
	if err != nil {
		t.Fatal(err)
	}
	body := fc.calls[0].body
	if !strings.Contains(body, `"services":["corewake-ios"]`) || !strings.Contains(body, `"platform":"ISSUE_PLATFORM_SERVER"`) {
		t.Errorf("request = %s", body)
	}
	if got := platformsOf(t, out); got["corewake-ios"] != "ios" {
		t.Errorf("platforms = %v", got)
	}
}

// --platform server leaves the apps' issues out.
func TestObsIssuesPlatformServerLeavesTheAppsOut(t *testing.T) {
	fc := &fakeCloudCaller{replies: map[string]string{cloudList: appAndServerIssues}}
	out, err := obsRunCloudApps(t, fc, declaredApps, "issues", "prod", "--json", "--platform", "server")
	if err != nil {
		t.Fatal(err)
	}
	if got := platformsOf(t, out); len(got) != 1 || got["api"] != "server" {
		t.Errorf("platforms = %v, want the api's only", got)
	}
}

// excludingRunner is a local ClickStack over a fixed list of issue rows, in
// list order: it honours the statement's `ServiceName != {p:String}`
// exclusions and its LIMIT, as ClickHouse would, so a test sees which rows a
// statement can reach.
type excludingRunner struct {
	rows [][]any
	ran  []string
}

var (
	excludedServiceRE = regexp.MustCompile(`ServiceName != \{(\w+):String\}`)
	issuesLimitRE     = regexp.MustCompile(`LIMIT (\d+)$`)
)

func (r *excludingRunner) Run(_ context.Context, st obsquery.Stmt, _ obsbackend.Limits) (obsbackend.Result, error) {
	r.ran = append(r.ran, st.SQL)
	if !strings.Contains(st.SQL, "GROUP BY fingerprint, service") {
		return obsbackend.Result{}, nil
	}
	excluded := map[string]bool{}
	for _, m := range excludedServiceRE.FindAllStringSubmatch(st.SQL, -1) {
		excluded[st.Params[m[1]]] = true
	}
	m := issuesLimitRE.FindStringSubmatch(st.SQL)
	if m == nil {
		return obsbackend.Result{}, fmt.Errorf("no LIMIT in %s", st.SQL)
	}
	limit, _ := strconv.Atoi(m[1])
	var res obsbackend.Result
	for _, row := range r.rows {
		if len(res.Rows) == limit {
			break
		}
		if !excluded[row[1].(string)] {
			res.Rows = append(res.Rows, row)
		}
	}
	return res, nil
}

// --platform server on the local backend excludes the apps in the statement,
// before its limit: a limit's worth of the apps' issues ahead of the
// server's does not hide the server's.
func TestObsIssuesPlatformServerLocalExcludesTheAppsBeforeTheLimit(t *testing.T) {
	row := func(fp, svc string) []any {
		return []any{fp, svc, "boom", "main.go in main", "", jn("1"), jn("1"),
			"2026-10-22 10:00:00.000000000", "2026-10-22 11:30:00.000000000", issueTrace, "v1", "v1", "", "users"}
	}
	r := &excludingRunner{rows: [][]any{
		row("1111111111111111", "corewake-ios"),
		row("2222222222222222", "corewake-android"),
		row("3333333333333333", "corewake-ios"),
		row(issueFP, "api"),
	}}
	facts := devFacts()
	facts.ClientApps = declaredApps
	out, _, err := obsRun(t, facts, r, "issues", "dev", "--json", "--platform", "server", "--limit", "2")
	if err != nil {
		t.Fatal(err)
	}
	if got := platformsOf(t, out); len(got) != 1 || got["api"] != "server" {
		t.Errorf("platforms = %v, want the api's issue past the apps' three", got)
	}
}

// pagedIssuesCaller answers ListIssues by the request's page token.
type pagedIssuesCaller struct {
	pages  map[string]string
	tokens []string
}

func (p *pagedIssuesCaller) Call(_ context.Context, procedure string, req, out any) error {
	if procedure != cloudList {
		return fmt.Errorf("unexpected call %s", procedure)
	}
	b, _ := json.Marshal(req)
	var in struct {
		PageToken string `json:"pageToken"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	p.tokens = append(p.tokens, in.PageToken)
	reply, ok := p.pages[in.PageToken]
	if !ok {
		return fmt.Errorf("no page %q", in.PageToken)
	}
	return json.Unmarshal([]byte(reply), out)
}

var iosIssueJSON = strings.NewReplacer(`"id":"ISS-7f3a"`, `"id":"ISS-a991"`, `"service":"api"`, `"service":"corewake-ios"`).Replace(cloudIssueJSON)

// --platform server on Reliant Cloud reads on past a page of only the apps'
// issues (the control plane cannot exclude a service), to the server's
// issues behind it.
func TestObsIssuesPlatformServerCloudReadsPastAnAppOnlyPage(t *testing.T) {
	p := &pagedIssuesCaller{pages: map[string]string{
		"":   `{"issues":[` + iosIssueJSON + `],"nextPageToken":"p2"}`,
		"p2": `{"issues":[` + cloudIssueJSON + `]}`,
	}}
	out, err := obsRunCloudApps(t, p, declaredApps, "issues", "prod", "--json", "--platform", "server")
	if err != nil {
		t.Fatal(err)
	}
	if got := platformsOf(t, out); len(got) != 1 || got["api"] != "server" {
		t.Errorf("platforms = %v, want the api's from the second page", got)
	}
	if len(p.tokens) != 2 || p.tokens[1] != "p2" {
		t.Errorf("page tokens read = %q, want the first page then p2", p.tokens)
	}
}

// Past maxExcludedPages of only the apps' issues the list stops, and the text
// output still shows where to read on from.
func TestObsIssuesPlatformServerCloudShowsTheTokenOfAnEmptiedPage(t *testing.T) {
	pages := map[string]string{}
	for i := 0; i <= maxExcludedPages; i++ {
		tok := ""
		if i > 0 {
			tok = "p" + strconv.Itoa(i)
		}
		pages[tok] = `{"issues":[` + iosIssueJSON + `],"nextPageToken":"p` + strconv.Itoa(i+1) + `"}`
	}
	p := &pagedIssuesCaller{pages: pages}
	out, err := obsRunCloudApps(t, p, declaredApps, "issues", "prod", "--platform", "server")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.tokens) != maxExcludedPages+1 {
		t.Errorf("read %d pages, want %d", len(p.tokens), maxExcludedPages+1)
	}
	if !strings.Contains(out, "no issues") || !strings.Contains(out, "(more: --page-token ") {
		t.Errorf("output = %q, want no issues and the token to read on from", out)
	}
}

// A mobile platform the env declares no app of, or a --service that is none
// of them, is a wrong request: it could only list nothing.
func TestObsIssuesPlatformOfNoDeclaredApp(t *testing.T) {
	for name, tc := range map[string]struct {
		apps []obsbackend.ClientApp
		args []string
		want string
	}{
		"no app of it":       {declaredApps, []string{"--platform", "react-native"}, "declares no react-native app"},
		"no apps at all":     {nil, []string{"--platform", "ios"}, "declares no ios app"},
		"service not an app": {declaredApps, []string{"--platform", "ios", "--service", "api"}, "names no ios app"},
		"unknown platform":   {declaredApps, []string{"--platform", "flutter"}, "use server, browser, ios, android or react-native"},
	} {
		t.Run(name, func(t *testing.T) {
			fc := &fakeCloudCaller{replies: map[string]string{cloudList: `{"issues":[]}`}}
			_, err := obsRunCloudApps(t, fc, tc.apps, append([]string{"issues", "prod"}, tc.args...)...)
			if exitCodeForError(err) != 1 || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v (exit %d), want exit 1 with %q", err, exitCodeForError(err), tc.want)
			}
			if len(fc.calls) != 0 {
				t.Errorf("a wrong request reached the control plane: %v", fc.calls)
			}
		})
	}
}

// One issue of a declared app is labelled too.
func TestObsIssueLabelsADeclaredAppsIssue(t *testing.T) {
	withSuspects(t, func(context.Context, string, []string) ([]suspect.Commit, error) { return nil, nil })
	fc := &fakeCloudCaller{replies: map[string]string{
		cloudIssue:    `{"issue":` + strings.NewReplacer(`"service":"api"`, `"service":"corewake-android"`).Replace(cloudIssueJSON) + `}`,
		cloudEvents:   `{"events":[]}`,
		cloudTimeline: `{}`,
	}}
	out, err := obsRunCloudApps(t, fc, declaredApps, "issue", "ISS-7f3a", "prod", "--json", "--events", "1")
	if err != nil {
		t.Fatal(err)
	}
	if p := decode(t, out)["issue"].(map[string]any)["platform"]; p != "android" {
		t.Errorf("platform = %v, want android", p)
	}
}
