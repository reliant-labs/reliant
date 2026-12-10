// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/grpc"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
)

var pinnedDigest = closuredigest.Prefix + strings.Repeat("ab", 32)

func fixedDigest(got *[]pinCurrentRequest) digestFetcher {
	return func(_ context.Context, req pinCurrentRequest) (string, error) {
		*got = append(*got, req)
		return pinnedDigest, nil
	}
}

// --pin-current becomes the --digest it stands for, in the same place, and
// forge never sees the flag. What the workflow is comes from the flags `secret
// allow` already has.
func TestPinCurrentIsReplacedByTheCurrentDigest(t *testing.T) {
	for name, tc := range map[string]struct {
		in   []string
		want []string
		ask  pinCurrentRequest
	}{
		"account workflow": {
			[]string{"env", "secret", "allow", "--env", "staging", "--workflow", "trader-bot", "--project", "p1", "--source", "account", "--workflow-id", "d-1", "--pin-current", "TRADER_KEY"},
			[]string{"env", "secret", "allow", "--env", "staging", "--workflow", "trader-bot", "--project", "p1", "--source", "account", "--workflow-id", "d-1", "--digest", pinnedDigest, "TRADER_KEY"},
			pinCurrentRequest{Source: "account", WorkflowID: "d-1", ProjectID: "p1"},
		},
		"project workflow, = forms, forge's own spelling": {
			[]string{"secret", "allow", "--pin-current", "--env=staging", "--workflow=w", "--project=p1", "--source=project", "--path=.reliant/workflows/w.yaml", "--host", "api.example.com", "K"},
			[]string{"secret", "allow", "--digest", pinnedDigest, "--env=staging", "--workflow=w", "--project=p1", "--source=project", "--path=.reliant/workflows/w.yaml", "--host", "api.example.com", "K"},
			pinCurrentRequest{Source: "project", Path: ".reliant/workflows/w.yaml", ProjectID: "p1"},
		},
		"a flag value spelled like a verb is not the verb": {
			[]string{"env", "secret", "allow", "--env", "allow", "--workflow", "secret", "--project", "p1", "--source", "project", "--path", "a/.reliant/workflows/x.yaml", "--pin-current", "K"},
			[]string{"env", "secret", "allow", "--env", "allow", "--workflow", "secret", "--project", "p1", "--source", "project", "--path", "a/.reliant/workflows/x.yaml", "--digest", pinnedDigest, "K"},
			pinCurrentRequest{Source: "project", Path: "a/.reliant/workflows/x.yaml", ProjectID: "p1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []pinCurrentRequest
			var stderr bytes.Buffer
			got, err := rewritePinCurrent(tc.in, fixedDigest(&asked), &stderr)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, []pinCurrentRequest{tc.ask}, asked)
			assert.Contains(t, stderr.String(), pinnedDigest)
		})
	}
}

// Anything that is not `secret allow --pin-current` is left alone and asks
// nothing; --pin-current=false is the flag's absence.
func TestPinCurrentLeavesEverythingElseAlone(t *testing.T) {
	for name, in := range map[string][]string{
		"no flag":                  {"env", "secret", "allow", "--env", "s", "--digest", pinnedDigest, "K"},
		"another forge command":    {"env", "deploy", "staging", "--pin-current"},
		"secret deny":              {"env", "secret", "deny", "--pin-current", "K"},
		"after the argument break": {"env", "secret", "allow", "--", "--pin-current"},
		"nothing":                  {},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []pinCurrentRequest
			got, err := rewritePinCurrent(in, fixedDigest(&asked), &bytes.Buffer{})
			require.NoError(t, err)
			assert.Equal(t, in, got)
			assert.Empty(t, asked)
		})
	}
	var asked []pinCurrentRequest
	got, err := rewritePinCurrent([]string{"secret", "allow", "--pin-current=false", "--env", "s", "K"}, fixedDigest(&asked), &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, []string{"secret", "allow", "--env", "s", "K"}, got)
	assert.Empty(t, asked)
}

// It refuses what it cannot answer, naming the missing flag, before it asks.
func TestPinCurrentRefusesWhatItCannotName(t *testing.T) {
	base := []string{"env", "secret", "allow", "--env", "s", "--workflow", "w", "--pin-current", "K"}
	for name, tc := range map[string]struct {
		extra []string
		want  string
	}{
		"no source":                  {[]string{"--project", "p"}, "--source"},
		"account without a draft id": {[]string{"--project", "p", "--source", "account"}, "--workflow-id"},
		"project without a path":     {[]string{"--project", "p", "--source", "project"}, "--path"},
		"no project":                 {[]string{"--source", "account", "--workflow-id", "d"}, "--project"},
		"with --digest":              {[]string{"--project", "p", "--source", "account", "--workflow-id", "d", "--digest", pinnedDigest}, "exclusive"},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []pinCurrentRequest
			in := append(append([]string(nil), base[:len(base)-1]...), tc.extra...)
			in = append(in, "K")
			_, err := rewritePinCurrent(in, fixedDigest(&asked), &bytes.Buffer{})
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, asked, "nothing is asked of the server")
		})
	}
	_, err := rewritePinCurrent([]string{"secret", "allow", "--pin-current=maybe"}, fixedDigest(new([]pinCurrentRequest)), &bytes.Buffer{})
	require.Error(t, err)

	_, err = rewritePinCurrent(append(append([]string(nil), base[:len(base)-1]...), "--project", "p", "--source", "account", "--workflow-id", "d", "K"),
		func(context.Context, pinCurrentRequest) (string, error) { return "", errors.New("no digest") }, &bytes.Buffer{})
	require.ErrorContains(t, err, "--pin-current: no digest")
}

func TestPinCurrentArgsOnlyTouchesReliantForge(t *testing.T) {
	root := NewRootCmd()
	in := []string{"workflow", "list", "--pin-current"}
	got, err := pinCurrentArgs(root, in, &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, in, got)

	in = []string{"forge", "env", "deploy", "staging"}
	got, err = pinCurrentArgs(root, in, &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, in, got)
}

func digestServer(t *testing.T, status int, body string, seen *map[string]any) *connection {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, grpc.WorkflowClosureDigestPath, r.URL.Path)
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		if seen != nil {
			_ = json.NewDecoder(r.Body).Decode(seen)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &connection{ServerURL: srv.URL, Token: "tok"}
}

func TestConnectionClosureDigest(t *testing.T) {
	var seen map[string]any
	conn := digestServer(t, http.StatusOK, `{"definition_digest":"`+pinnedDigest+`"}`, &seen)
	got, err := conn.closureDigest(context.Background(), pinCurrentRequest{Source: "account", WorkflowID: "d-1", ProjectID: "p1"})
	require.NoError(t, err)
	assert.Equal(t, pinnedDigest, got)
	assert.Equal(t, map[string]any{"source": "account", "workflow_id": "d-1", "project_id": "p1"}, seen)

	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"no digest, with its reason":   {200, `{"digest_unavailable_reason":"dynamic_ref"}`, "chosen at run time"},
		"no digest, no reason":         {200, `{}`, "no reason was given"},
		"shadowed":                     {200, `{"digest_unavailable_reason":"shadowed"}`, "same name from another source"},
		"a digest of another version":  {200, `{"definition_digest":"wfc2:abc"}`, "not one this CLI knows"},
		"not json":                     {200, `nope`, "not understood"},
		"unreadable workflow":          {404, ``, "cannot read it"},
		"not signed in":                {401, ``, "not signed in"},
		"the server's own refusal":     {400, "invalid request\n", "the server refused the request: invalid request"},
		"a refusal with no text":       {400, ``, "the server refused the request: no reason was given"},
		"a refusal that is not a line": {400, "a\x1b[31mb", "the server refused the request: no reason was given"},
		"a server that predates this":  {405, ``, "does not support"},
		"a digest cut short":           {200, `{"definition_digest":"` + closuredigest.Prefix + `abc"}`, "not one this CLI knows"},
		"an upper-case digest":         {200, `{"definition_digest":"` + closuredigest.Prefix + strings.Repeat("AB", 32) + `"}`, "not one this CLI knows"},
		"a digest with trailing text":  {200, `{"definition_digest":"` + pinnedDigest + `x"}`, "not one this CLI knows"},
		"a server that cannot compute": {503, ``, "try again"},
	} {
		t.Run(name, func(t *testing.T) {
			conn := digestServer(t, tc.status, tc.body, nil)
			_, err := conn.closureDigest(context.Background(), pinCurrentRequest{Source: "account", WorkflowID: "d"})
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestServerMessageTruncatesOnARuneBoundary(t *testing.T) {
	long := strings.Repeat("é", 150)
	got := serverMessage([]byte(long))
	assert.True(t, utf8.ValidString(got))
	assert.LessOrEqual(t, len(got), 200)
	assert.NotEmpty(t, got)
	assert.Equal(t, "short", serverMessage([]byte(" short\n")))
}
