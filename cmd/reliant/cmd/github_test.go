// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	forgecli "github.com/reliant-labs/forge/cli"
	"github.com/reliant-labs/reliant/internal/forgecred"
)

const ghBotTestToken = "ghs_FAKEBOTTOKEN0123456789"

type recordedGitHub struct {
	reqs   []githubTokenRequest
	ghArgs []string
	ghEnv  []string
}

func (r *recordedGitHub) fetch(err error) githubTokenFetcher {
	return func(_ context.Context, _ *cobra.Command, _ forgecred.Pin, req githubTokenRequest) (githubBotToken, error) {
		r.reqs = append(r.reqs, req)
		if err != nil {
			return githubBotToken{}, err
		}
		return githubBotToken{Token: ghBotTestToken, BotLogin: "reliant-labs[bot]", Repository: req.Owner + "/" + req.Repo,
			ExpiresAt: "2030-01-02T03:04:05Z"}, nil
	}
}

func (r *recordedGitHub) run(code int) ghRunner {
	return func(_ *cobra.Command, args, env []string) (int, error) {
		r.ghArgs, r.ghEnv = args, env
		return code, nil
	}
}

func runGitHubCmd(t *testing.T, fetch githubTokenFetcher, run ghRunner, args ...string) (string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := newGitHubCmdWith(fetch, run)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestGitHubToken_AppIsScopedToOneRepository(t *testing.T) {
	var rec recordedGitHub
	out, err := runGitHubCmd(t, rec.fetch(nil), rec.run(0), "token", "--repo", "reliant-labs/forge",
		"--permission", "pull_requests=write", "--permission", "issues=read")
	if err != nil {
		t.Fatal(err)
	}
	if out != ghBotTestToken+"\n" {
		t.Errorf("stdout = %q, want the token alone", out)
	}
	want := githubTokenRequest{As: "app", Owner: "reliant-labs", Repo: "forge",
		Permissions: map[string]string{"pull_requests": "write", "issues": "read"}}
	if len(rec.reqs) != 1 || rec.reqs[0].As != want.As || rec.reqs[0].Owner != want.Owner || rec.reqs[0].Repo != want.Repo ||
		len(rec.reqs[0].Permissions) != 2 || rec.reqs[0].Permissions["issues"] != "read" {
		t.Errorf("requested %+v, want %+v", rec.reqs, want)
	}
}

func TestGitHubToken_JSONSaysWhoItSpeaksAs(t *testing.T) {
	var rec recordedGitHub
	out, err := runGitHubCmd(t, rec.fetch(nil), rec.run(0), "token", "--as", "app", "--repo", "acme/api", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got githubBotToken
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %q", out)
	}
	if got.Token != ghBotTestToken || got.BotLogin != "reliant-labs[bot]" || got.Repository != "acme/api" || got.ExpiresAt == "" {
		t.Errorf("json = %+v", got)
	}
}

func TestGitHubToken_RefusesWhatItCannotScope(t *testing.T) {
	for name, args := range map[string][]string{
		"app without repo":       {"token"},
		"repo without owner":     {"token", "--repo", "forge"},
		"nested repo":            {"token", "--repo", "a/b/c"},
		"bad permission":         {"token", "--repo", "a/b", "--permission", "pull_requests"},
		"unknown identity":       {"token", "--as", "admin", "--repo", "a/b"},
		"user with a repo scope": {"token", "--as", "user", "--repo", "a/b"},
	} {
		t.Run(name, func(t *testing.T) {
			var rec recordedGitHub
			if _, err := runGitHubCmd(t, rec.fetch(nil), rec.run(0), args...); err == nil {
				t.Fatal("want an error")
			}
			if len(rec.reqs) != 0 {
				t.Errorf("fetched a token: %+v", rec.reqs)
			}
		})
	}
}

func TestGitHubToken_UserAsksForTheUsersToken(t *testing.T) {
	var rec recordedGitHub
	if _, err := runGitHubCmd(t, rec.fetch(nil), rec.run(0), "token", "--as", "user"); err != nil {
		t.Fatal(err)
	}
	if len(rec.reqs) != 1 || rec.reqs[0].As != "user" || rec.reqs[0].Owner != "" {
		t.Errorf("requested %+v", rec.reqs)
	}
}

func TestGitHubToken_FetchErrorPrintsNoToken(t *testing.T) {
	var rec recordedGitHub
	out, err := runGitHubCmd(t, rec.fetch(errors.New("you cannot push to acme/api")), rec.run(0), "token", "--repo", "acme/api")
	if err == nil || !strings.Contains(err.Error(), "cannot push") || out != "" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestGitHubGH_RunsGHAsTheBotInTheRepository(t *testing.T) {
	var rec recordedGitHub
	t.Setenv("GH_TOKEN", "gho_OWNERTOKEN")
	t.Setenv("GITHUB_TOKEN", "gho_OWNERTOKEN")
	t.Setenv("GH_HOST", "example.com")
	t.Setenv("GH_REPO", "someone/else")
	_, err := runGitHubCmd(t, rec.fetch(nil), rec.run(0), "gh", "--repo", "reliant-labs/reliant", "--",
		"pr", "merge", "12", "--squash", "--auto", "--match-head-commit", "abc")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rec.ghArgs, []string{"pr", "merge", "12", "--squash", "--auto", "--match-head-commit", "abc"}) {
		t.Errorf("gh args = %q", rec.ghArgs)
	}
	env := strings.Join(rec.ghEnv, "\n")
	if strings.Contains(env, "gho_OWNERTOKEN") || strings.Contains(env, "GH_HOST=") || strings.Contains(env, "someone/else") {
		t.Errorf("gh could still act as another identity or repository:\n%s", env)
	}
	if !slices.Contains(rec.ghEnv, "GH_TOKEN="+ghBotTestToken) || !slices.Contains(rec.ghEnv, "GH_REPO=reliant-labs/reliant") {
		t.Errorf("gh env lacks the bot token or its repository")
	}
}

func TestGitHubGH_PassesGHsExitCode(t *testing.T) {
	var rec recordedGitHub
	_, err := runGitHubCmd(t, rec.fetch(nil), rec.run(4), "gh", "--repo", "a/b", "--", "pr", "view", "1")
	if got := forgecli.ExitCode(err); got != 4 {
		t.Fatalf("exit code = %d (err %v), want gh's 4", got, err)
	}
}

func TestGitHubGH_NeedsTheDash(t *testing.T) {
	var rec recordedGitHub
	if _, err := runGitHubCmd(t, rec.fetch(nil), rec.run(0), "gh", "--repo", "a/b", "pr", "view", "1"); err == nil {
		t.Fatal("want an error when gh's args are not after --")
	}
	if len(rec.reqs) != 0 || rec.ghArgs != nil {
		t.Error("minted or ran without --")
	}
}

func TestGitHubGH_FetchErrorRunsNothing(t *testing.T) {
	var rec recordedGitHub
	if _, err := runGitHubCmd(t, rec.fetch(errors.New("not installed")), rec.run(0), "gh", "--repo", "a/b", "--", "pr", "view", "1"); err == nil {
		t.Fatal("want an error")
	}
	if rec.ghArgs != nil {
		t.Error("ran gh without a token")
	}
}

// The token RPCs admit only a daemon credential, so a CLI login is never
// offered: listed first, it spent the deadline on a refusal.
func TestDaemonSessionsOnly_DropsCLILoginsInOrder(t *testing.T) {
	got := daemonSessionsOnly([]forgecred.Session{
		{Server: "https://api.example.com", Token: "cli", Kind: "cli"},
		{Server: "https://api.example.com", Token: "d1", Kind: sessionKindDaemon},
		{Server: "https://api.other.com", Token: "cli2", Kind: "cli"},
		{Server: "https://api.other.com", Token: "d2", Kind: sessionKindDaemon},
	})
	var tokens []string
	for _, s := range got {
		tokens = append(tokens, s.Token)
	}
	if !slices.Equal(tokens, []string{"d1", "d2"}) {
		t.Fatalf("daemonSessionsOnly kept %v, want [d1 d2]", tokens)
	}
}

func TestGitHubGH_ResumesWatchWithSplitAuthenticationError(t *testing.T) {
	const message = "failed to get run: HTTP 401: Bad credentials (https://api.github.com/...)\n"
	// Exercise every boundary, including inside both phrases and between them.
	for split := 1; split < len(message); split++ {
		var rec recordedGitHub
		var forwarded bytes.Buffer
		runs := 0
		run := func(cmd *cobra.Command, _, _ []string) (int, error) {
			runs++
			if runs > 1 {
				return 0, nil
			}
			for _, chunk := range []string{message[:split], message[split:]} {
				n, err := cmd.ErrOrStderr().Write([]byte(chunk))
				if err != nil || n != len(chunk) {
					t.Fatalf("split %d: Write = %d, %v", split, n, err)
				}
			}
			return 1, nil
		}
		cmd := newGitHubCmdWith(rec.fetch(nil), run)
		cmd.SetErr(&forwarded)
		cmd.SetArgs([]string{"gh", "--repo", "a/b", "--", "run", "watch", "123"})
		if err := cmd.Execute(); err != nil || runs != 2 || len(rec.reqs) != 2 {
			t.Fatalf("split %d: err %v, %d runs, %d tokens; want one resume", split, err, runs, len(rec.reqs))
		}
		if !strings.HasPrefix(forwarded.String(), message) {
			t.Fatalf("split %d: stderr changed: %q", split, forwarded.String())
		}
	}
}

func TestBadCredentialsWriterBoundedState(t *testing.T) {
	var forwarded bytes.Buffer
	writer := &badCredentialsWriter{w: &forwarded}
	message := strings.Repeat("x", 10000) + "HTTP 401: Bad credentials\n"
	for i := range len(message) {
		_, _ = writer.Write([]byte{message[i]})
		if len(writer.recent) > 1024 {
			t.Fatal("detection state exceeded its bound")
		}
	}
	if !writer.seen || forwarded.String() != message {
		t.Fatal("expected detection and unchanged stderr")
	}
}

// A token minted for a watch may expire while the watch runs. GitHub then
// refuses gh with 401 and gh exits 1 though the run is still going (bug report
// 0e0d2d58). A read-only watch is resumed with a fresh token, a bounded number
// of times; any other command keeps gh's exit code.
func TestGitHubGH_ResumesAWatchWhoseTokenExpired(t *testing.T) {
	refused := func(times int) (ghRunner, *int) {
		runs := 0
		return func(cmd *cobra.Command, _, _ []string) (int, error) {
			runs++
			if runs <= times {
				_, _ = cmd.ErrOrStderr().Write([]byte("failed to get run: HTTP 401: Bad credentials (https://api.github.com/...)\n"))
				return 1, nil
			}
			return 0, nil
		}, &runs
	}

	var rec recordedGitHub
	run, runs := refused(1)
	_, err := runGitHubCmd(t, rec.fetch(nil), run, "gh", "--repo", "a/b", "--", "run", "watch", "123", "--exit-status")
	if err != nil || *runs != 2 || len(rec.reqs) != 2 {
		t.Fatalf("run watch: err %v, gh ran %d times, %d tokens fetched; want one resume with a fresh token", err, *runs, len(rec.reqs))
	}

	rec = recordedGitHub{}
	run, runs = refused(1)
	_, _ = runGitHubCmd(t, rec.fetch(nil), run, "gh", "--repo", "a/b", "--", "pr", "checks", "12", "--watch")
	if *runs != 2 {
		t.Fatalf("pr checks --watch ran %d times; want it resumed", *runs)
	}

	rec = recordedGitHub{}
	run, runs = refused(100)
	_, err = runGitHubCmd(t, rec.fetch(nil), run, "gh", "--repo", "a/b", "--", "run", "watch", "123")
	if got := forgecli.ExitCode(err); got != 1 || *runs != 1+ghWatchTokenRetries {
		t.Fatalf("a token refused every time: exit %d after %d runs; want gh's 1 after %d", got, *runs, 1+ghWatchTokenRetries)
	}

	for _, args := range [][]string{{"pr", "merge", "12"}, {"pr", "checks", "12"}, {"run", "view", "1"}} {
		rec = recordedGitHub{}
		run, runs = refused(1)
		_, err = runGitHubCmd(t, rec.fetch(nil), run, append([]string{"gh", "--repo", "a/b", "--"}, args...)...)
		if got := forgecli.ExitCode(err); got != 1 || *runs != 1 {
			t.Fatalf("%q: exit %d after %d runs; want gh's 1, never re-run", args, got, *runs)
		}
	}
}
