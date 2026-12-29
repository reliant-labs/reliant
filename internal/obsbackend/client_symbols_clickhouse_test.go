package obsbackend_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/clientsymbols"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/obstest"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/symbolicate"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// The dSYM fixture pkg/symbolicate's tests resolve against atos.
const (
	shopDSYM = "../../pkg/symbolicate/testdata/apple/Shop"
	shopUUID = "96E12566-0C19-32E6-AFAA-8CC6DB7D4FCC"
)

// metricKitStack is a crashed thread of the fixture app, as opentelemetry-swift
// writes MetricKit's call stack tree (simplified form): the trap in
// libswiftCore (the crash report's frame 0), then return addresses into Shop.
func metricKitStack(offsets ...int) string {
	frames := []string{`{"binaryName":"libswiftCore.dylib","binaryUUID":"7EBA7EF0-57D2-3155-B45D-1A4D40A732F3","offsetAddress":229864}`}
	for _, o := range offsets {
		frames = append(frames, fmt.Sprintf(`{"binaryName":"Shop","binaryUUID":"%s","offsetAddress":%d}`, shopUUID, o))
	}
	return `{"callStackPerThread":true,"callStacks":[{"threadAttributed":true,"callStackFrames":[` + strings.Join(frames, ",") + `]}]}`
}

// TestClientIssuesGroupBySymbolicatedFramesAgainstClickHouse is the point of
// filing an app's dSYMs: three Swift traps that report the same exception
// type and message are ONE issue by the server fingerprint, and two once the
// build's debug files are filed, one per crash site, whichever spelling the
// stack came in. A record that names its own group keeps it, and counts stay
// exact because the database does the grouping.
func TestClientIssuesGroupBySymbolicatedFramesAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the issue statements against it")
	runner, write := obstest.Start(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := func(i int) string {
		return fmt.Sprintf("toDateTime64('%s', 9)", now.Add(-time.Duration(60-i)*time.Minute).Format("2006-01-02 15:04:05.000000000"))
	}
	crash := func(i int, svc, stack, extra string) string {
		return fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, SeverityNumber, ServiceName, Body, ResourceAttributes, LogAttributes, EventName)
SELECT %s, 0, '%s', '', map('service.name','%s','deployment.environment.name','dev','service.version','1.4.0+412','app.build','412'),
       map('exception.type','EXC_BREAKPOINT','exception.message','Trace, breakpoint, etc.','exception.stacktrace','%s'%s), 'metrickit.diagnostic.crash'`,
			at(i), svc, svc, stack, extra)
	}
	siteA := metricKitStack(15560, 15720, 14948)
	// Site A again, as a crash report prints it: another stack text, the
	// same frames.
	siteAText := "0   libswiftCore.dylib  0x000000018f3d01e8 0x18f398000 + 229864\n" +
		"1   Shop  0x0000000100003cc8 0x100000000 + 15560\n2   Shop  0x0000000100003d68 0x100000000 + 15720\n" +
		"3   Shop  0x0000000100003a64 0x100000000 + 14948"
	siteB := metricKitStack(14948)
	write(t, strings.Join([]string{
		crash(1, "shop", siteA, ""),
		crash(2, "shop", siteA, ""),
		crash(3, "shop", siteAText, ""),
		crash(4, "shop", siteB, ""),
		crash(5, "shop", siteA, ",'error.group','checkout.trap'"),
	}, ";\n")+";")

	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-2 * time.Hour), To: now}}
	list := func(l obsbackend.Local) map[string]obsbackend.Issue {
		t.Helper()
		res, err := l.ListIssues(context.Background(), obsbackend.ListIssuesRequest{Narrow: n, Limit: 20})
		if err != nil {
			t.Fatalf("ListIssues: %v\n%+v", err, res.Statements)
		}
		out := map[string]obsbackend.Issue{}
		for _, i := range res.Issues {
			out[i.ID] = i
		}
		return out
	}

	// Before: no debug files. Sites A and B are one issue (4 events); the
	// grouped record is its own.
	before := list(obsbackend.Local{Env: "dev", Runner: runner, Symbols: clientsymbols.ForEnv(t.TempDir(), "dev")})
	if len(before) != 2 {
		t.Fatalf("issues before symbols = %+v, want 2", before)
	}
	var lumped obsbackend.Issue
	for _, i := range before {
		if i.Events == 4 {
			lumped = i
		}
	}
	if lumped.ID == "" || !strings.HasPrefix(lumped.ID, obsquery.LocalIssuePrefix) {
		t.Fatalf("before symbols, the three traps should be one sfp issue of 4 events: %+v", before)
	}

	// File build 412's dSYM.
	store := clientsymbols.ForEnv(t.TempDir(), "dev")
	if _, err := store.Put("shop", "412", []string{shopDSYM}, symbolicate.AssembleOptions{}); err != nil {
		t.Fatal(err)
	}
	l := obsbackend.Local{Env: "dev", Runner: runner, Symbols: store}
	after := list(l)
	if len(after) != 3 {
		t.Fatalf("issues after symbols = %+v, want 3 (site A, site B, the grouped record)", after)
	}
	var a, b, grouped obsbackend.Issue
	for _, i := range after {
		switch {
		case strings.HasPrefix(i.ID, obsquery.LocalSymbolicatedIssuePrefix) && i.Events == 3:
			a = i
		case strings.HasPrefix(i.ID, obsquery.LocalSymbolicatedIssuePrefix) && i.Events == 1:
			b = i
		case strings.HasPrefix(i.ID, obsquery.LocalIssuePrefix):
			grouped = i
		}
	}
	if a.ID == "" || b.ID == "" || grouped.ID == "" || grouped.Events != 1 {
		t.Fatalf("after symbols = %+v", after)
	}
	if a.Culprit != "main.swift in Cart.checkout" {
		t.Errorf("site A culprit = %q, want main.swift in Cart.checkout", a.Culprit)
	}
	if b.Culprit == a.Culprit {
		t.Errorf("sites A and B share culprit %q", a.Culprit)
	}

	// obs issue: the newest stack's frames, read through the dSYM.
	got, err := l.GetIssue(context.Background(), obsbackend.GetIssueRequest{Narrow: n, ID: a.ID})
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if got.Issue.ID != a.ID || got.Issue.Events != 3 {
		t.Errorf("GetIssue issue = %+v", got.Issue)
	}
	if got.Symbolication == nil || !got.Symbolication.Symbolicated || got.Symbolication.Build != "412" {
		t.Fatalf("symbolication = %+v", got.Symbolication)
	}
	// Frame 0 is the trap in libswiftCore, whose dSYM is Apple's: as reported.
	if len(got.Frames) < 2 || got.Frames[0].Symbolicated || got.Frames[1].Function != "Cart.checkout" || got.Frames[1].Line != 14 || !got.Frames[1].Symbolicated {
		t.Errorf("frames = %+v", got.Frames)
	}
	if len(got.ByVersion) != 1 || got.ByVersion[0].Events != 3 {
		t.Errorf("by version = %+v", got.ByVersion)
	}
	events, err := l.ListIssueEvents(context.Background(), obsbackend.ListIssueEventsRequest{Narrow: n, ID: a.ID, Limit: 10})
	if err != nil || len(events.Events) != 3 {
		t.Errorf("ListIssueEvents = %d events, %v", len(events.Events), err)
	}

	// The crash issues obs check --client reads group as the list does, by
	// the same rekey, and carry the list's ids.
	crashes, err := obsbackend.ClientCrashIssues(context.Background(), l, obsbackend.ClientBuildsRequest{Narrow: n, App: "shop"})
	if err != nil {
		t.Fatalf("ClientCrashIssues: %v\n%+v", err, crashes.Statements)
	}
	ids := map[string]uint64{}
	for _, c := range crashes.Rows {
		ids[crashes.IssueID(c.Fingerprint)] += c.Events
	}
	if ids[a.ID] != 3 || ids[b.ID] != 1 || ids[grouped.ID] != 1 || len(ids) != 3 {
		t.Errorf("crash issues = %v, want %s:3 %s:1 %s:1", ids, a.ID, b.ID, grouped.ID)
	}
}

func TestClientNativeExitUsesExitedBuildAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the issue statements against it")
	runner, write := obstest.Start(t)
	text, err := os.ReadFile("../../pkg/symbolicate/testdata/ndk/abort.txt")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	stack := strings.ReplaceAll(strings.ReplaceAll(string(text), "\\", "\\\\"), "'", "\\'")
	// 412 reports the previous process's native exit from 411. A second
	// record omits exit.build to exercise the resource-build fallback.
	for _, extra := range []string{",'app.exit.build','411'", ""} {
		write(t, fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, SeverityNumber, ServiceName, ResourceAttributes, LogAttributes, EventName)
SELECT toDateTime64('2026-12-01 11:30:00', 9), 17, 'shop',
map('service.name','shop','deployment.environment.name','dev','app.build','412'),
map('exception.type','SIGABRT','exception.stacktrace','%s'%s), 'app.exit'`, stack, extra))
	}
	store := clientsymbols.ForEnv(t.TempDir(), "dev")
	for build, lib := range map[string]string{"411": "libshop.so", "412": "dwarf5/libshop.so"} {
		if _, err := store.Put("shop", build, []string{"../../pkg/symbolicate/testdata/ndk/" + lib}, symbolicate.AssembleOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	l := obsbackend.Local{Env: "dev", Runner: runner, Symbols: store}
	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-time.Hour), To: now}}
	res, err := l.ListIssues(context.Background(), obsbackend.ListIssuesRequest{Narrow: n, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Issues) != 2 {
		t.Fatalf("issues = %+v, want resolved 411 exit and unresolved fallback", res.Issues)
	}
	var resolved bool
	for _, issue := range res.Issues {
		if !strings.HasPrefix(issue.ID, obsquery.LocalSymbolicatedIssuePrefix) {
			continue
		}
		resolved = true
		got, err := l.GetIssue(context.Background(), obsbackend.GetIssueRequest{Narrow: n, ID: issue.ID})
		if err != nil {
			t.Fatal(err)
		}
		if issue.Events != 1 || got.Symbolication == nil || !got.Symbolication.Symbolicated || got.Symbolication.Build != "411" {
			t.Fatalf("exit = %+v, symbolication = %+v", issue, got.Symbolication)
		}
	}
	if !resolved {
		t.Fatalf("411 exit was not symbolicated: %+v", res.Issues)
	}
}
