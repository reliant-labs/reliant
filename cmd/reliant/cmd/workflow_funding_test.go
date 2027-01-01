// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

var updateProvidersGolden = flag.Bool("update-providers-golden", false,
	"rewrite testdata/providers/*.golden from the current output")

// checkProvidersGolden compares got with testdata/providers/<name>.
// Regenerate with: go test ./cmd/reliant/cmd -run 'TestWorkflowFunding|TestFundingWatch' -update-providers-golden
func checkProvidersGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "providers", name)
	if *updateProvidersGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s (regenerate with -update-providers-golden): %v", path, err)
	}
	if got != string(want) {
		t.Errorf("%s differs (regenerate with -update-providers-golden)\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

type fakeProviderAccounts struct {
	reliantv1connect.UnimplementedProviderAccountServiceHandler
	mu       sync.Mutex
	question *reliantv1.PersonalFundingQuestion
	reads    int
	// read, when set, is signalled (without blocking) on every question read.
	read chan struct{}
}

func (f *fakeProviderAccounts) GetPersonalFundingQuestion(context.Context, *connect.Request[reliantv1.GetPersonalFundingQuestionRequest]) (*connect.Response[reliantv1.GetPersonalFundingQuestionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.read != nil {
		select {
		case f.read <- struct{}{}:
		default:
		}
	}
	return connect.NewResponse(&reliantv1.GetPersonalFundingQuestionResponse{Question: f.question}), nil
}

func (f *fakeProviderAccounts) setQuestion(q *reliantv1.PersonalFundingQuestion) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.question = q
}

// runWithFunding runs the CLI against a server that answers f.
func runWithFunding(t *testing.T, f *fakeProviderAccounts, args ...string) (string, string, error) {
	t.Helper()
	isolateCLI(t)
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewProviderAccountServiceHandler(f))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	loginFor(t, srv.URL, fakeLoginToken)
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	return executeRootSplit(t, args...)
}

func strp(s string) *string { return &s }

func askedQuestion() *reliantv1.PersonalFundingQuestion {
	return &reliantv1.PersonalFundingQuestion{
		ChatId: "chat-1", OrgId: "org-acme", Reason: reliantv1.PersonalFundingQuestion_REASON_LIMITED,
		State: reliantv1.PersonalFundingQuestion_STATE_ASKED, Model: "claude-opus-4",
		PersonalProvider: "claude", PersonalAccountLabel: "alice@example.com",
		OrgResetAt: strp("2026-11-13T15:40:00Z"), AskedAt: "2026-11-13T12:00:00Z",
	}
}

func TestWorkflowFundingShowsAnOpenQuestionAndExits4(t *testing.T) {
	f := &fakeProviderAccounts{}
	f.setQuestion(askedQuestion())
	stdout, _, err := runWithFunding(t, f, "workflow", "funding", "chat-1")
	var open fundingOpenError
	if err == nil || !errors.As(err, &open) || open.ExitCode() != 4 {
		t.Fatalf("want exit 4 for an open question, got %v", err)
	}
	checkProvidersGolden(t, "funding_asked.golden", stdout)
}

func TestWorkflowFundingNoQuestion(t *testing.T) {
	stdout, stderr, err := runWithFunding(t, &fakeProviderAccounts{}, "workflow", "funding", "chat-1")
	if err != nil {
		t.Fatalf("workflow funding: %v (stderr %s)", err, stderr)
	}
	checkProvidersGolden(t, "funding_none.golden", stdout)
}

// A follow never prompts and never answers: it prints one line each time the
// run starts waiting on the question (a new asked_at), and the run keeps
// waiting. It reads only, so it cannot spend the person's own account.
func TestFundingWatchPrintsOneLinePerQuestion(t *testing.T) {
	f := &fakeProviderAccounts{read: make(chan struct{}, 1)}
	f.setQuestion(askedQuestion())
	var out syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		watchFundingQuestion(ctx, f, "chat-1", &out, time.Microsecond)
		close(done)
	}()
	waitFor(t, f, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.reads >= 5 })
	q := askedQuestion()
	q.AskedAt = "2026-11-13T13:00:00Z" // asked again later
	f.setQuestion(q)
	waitFor(t, f, func() bool { return strings.Count(out.String(), "\n") >= 2 })
	// Answered: the question is gone, and later reads print nothing more.
	f.mu.Lock()
	f.question = nil
	after := f.reads
	f.mu.Unlock()
	waitFor(t, f, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.reads >= after+3 })
	cancel()
	<-done
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("want one line per asking (2), got %d:\n%s", len(lines), out.String())
	}
	checkProvidersGolden(t, "funding_notice.golden", lines[0]+"\n")
}

// --- helpers -------------------------------------------------------------

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// waitFor blocks until ok holds, re-checking each time the watcher reads the
// question (f.read is signalled on every read), so nothing depends on a clock.
// A watcher that stopped reading fails the test by the go test timeout.
func waitFor(t *testing.T, f *fakeProviderAccounts, ok func() bool) {
	t.Helper()
	for !ok() {
		<-f.read
	}
}

// The follow's diagnostics come from several goroutines (the SDK's log, the
// hooks, the funding watcher) into one stderr that may be any io.Writer: the
// locked writer keeps each write whole. Run under -race to see a bare
// bytes.Buffer fail.
func TestFollowDiagnosticsAreSerialized(t *testing.T) {
	var buf bytes.Buffer
	w := &lockedWriter{w: &buf}
	var wg sync.WaitGroup
	const writers, lines = 8, 200
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range lines {
				fmt.Fprintf(w, "writer-%d\n", i)
			}
		}()
	}
	wg.Wait()
	got := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(got) != writers*lines {
		t.Fatalf("want %d whole lines, got %d", writers*lines, len(got))
	}
	for _, l := range got {
		if !strings.HasPrefix(l, "writer-") || len(l) != len("writer-0") {
			t.Fatalf("interleaved line %q", l)
		}
	}
}
