package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/dbquery/kubedial"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// serverRouteFixture is externalFixture's env, whose database declares that the
// control plane runs its queries.
var serverRouteFixture = strings.Replace(fmt.Sprintf(externalFixture, "ledger", "ledger_ro"),
	`"sslmode":"require"`, `"sslmode":"require","query_via":"control_plane"`, 1)

const serverRouteReply = `{"columns":[{"name":"n","pgType":"int8"}],"rows":[{"values":[1]}],"durationMs":"2","replica":"rw","auditId":"aud-9","sqlSha256":"abc","database":"ledger"}`

// withFakeKube serves a cluster holding the external database's password
// Secret and a ready pooler pod whose port nothing answers, so a test can see
// whether forge read the Secret.
func withFakeKube(t *testing.T) *fake.Clientset {
	t.Helper()
	ready := true
	cs := fake.NewClientset([]runtime.Object{
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "ledger-ro"}, Data: map[string][]byte{"password": []byte("pw")}},
		&discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "pgbouncer-x", Labels: map[string]string{discoveryv1.LabelServiceName: "pgbouncer"}},
			Ports:      []discoveryv1.EndpointPort{{Port: new(int32(6432))}},
			Endpoints: []discoveryv1.Endpoint{{
				Conditions: discoveryv1.EndpointConditions{Ready: &ready},
				TargetRef:  &corev1.ObjectReference{Kind: "Pod", Name: "pgbouncer-0"},
			}},
		},
	}...)
	prev := newDBQueryClient
	newDBQueryClient = func(string) (*kubedial.Client, error) {
		return kubedial.NewWithClientset(cs, &fakeDBPods{addr: "127.0.0.1:1"}), nil
	}
	t.Cleanup(func() { newDBQueryClient = prev })
	return cs
}

// runDBQueryCmdStderr is runDBQueryCmd keeping stderr apart, where the
// transport's notes go.
func runDBQueryCmdStderr(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	prev := liveReleaseAt
	liveReleaseAt = func(context.Context, string, time.Time) (*liveRelease, error) { return nil, nil }
	t.Cleanup(func() { liveReleaseAt = prev })
	cmd := newDBCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"query"}, args...))
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

// A self-run env's external database that declares query_via = "control_plane"
// is queried by the control plane, however it was picked: forge reads no Secret
// and prints no note.
func TestDBQueryServerRouteRunsThroughTheControlPlane(t *testing.T) {
	testkit.Slow(t, "execs git")
	cs := withFakeKube(t)
	withKCLFixture(t, serverRouteFixture)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	for name, pick := range map[string][]string{
		"the env's only database": nil,
		"--database":              {"--database", "ledger"},
		"through a workload":      {"--workload", "ledger-api"},
	} {
		t.Run(name, func(t *testing.T) {
			server := &fakeQueryDatabase{reply: serverRouteReply}
			withHostedDB(t, server)
			args := append([]string{"prod", "select 1", "--json", "--confirm-env", "prod", "--reason", "ISS-1"}, pick...)
			out, errOut, err := runDBQueryCmdStderr(t, args...)
			if err != nil {
				t.Fatalf("query: %v\n%s", err, out)
			}
			if len(server.bodies) != 1 {
				t.Fatalf("calls = %d, want 1", len(server.bodies))
			}
			body := server.bodies[0]
			if body["environmentId"] != "env-prod-1" || body["database"] != "ledger" || body["confirmEnvId"] != "env-prod-1" || body["reason"] != "ISS-1" {
				t.Errorf("request = %v", body)
			}
			var doc dbQueryDocument
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !doc.OK || doc.Scope == nil || doc.Scope.Transport != "control-plane" || doc.Scope.Database != "ledger" || doc.Scope.Policy != "" {
				t.Errorf("doc ok=%v scope=%+v", doc.OK, doc.Scope)
			}
			if doc.Audit == nil || doc.Audit.ID != "aud-9" || doc.Audit.Record != "" {
				t.Errorf("audit = %+v, want the control plane's", doc.Audit)
			}
			if strings.Contains(errOut, "advisory") {
				t.Errorf("stderr = %q", errOut)
			}
		})
	}
	if n := len(cs.Actions()); n != 0 {
		t.Errorf("forge called the cluster %d times: %v", n, cs.Actions())
	}
}

// What the server route refuses or cannot answer is the answer, with the exit
// code a hosted env's has: forge never falls back to reading the Secret.
func TestDBQueryServerRouteRefusalsExitAsHostedAndNeverFallBack(t *testing.T) {
	testkit.Slow(t, "execs git")
	cs := withFakeKube(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	grant := &cloud.Error{Code: cloud.CodePermissionDenied, Message: "you do not hold the db:query grant for this environment"}

	run := func(fixture string, serverErr error) dbQueryDocument {
		t.Helper()
		withKCLFixture(t, fixture)
		withHostedDB(t, &fakeQueryDatabase{err: serverErr})
		out, _, err := runDBQueryCmdStderr(t, "prod", "select 1", "--json", "--confirm-env", "prod", "--reason", "ISS-1")
		var doc dbQueryDocument
		if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
			t.Fatalf("not one JSON document: %v\n%s", jerr, out)
		}
		if got := exitCodeForError(err); got != doc.ExitCode {
			t.Errorf("exit = %d, document says %d", got, doc.ExitCode)
		}
		return doc
	}

	hosted := run(hostedDBQueryFixture("audited"), grant)
	selfRun := run(serverRouteFixture, grant)
	if selfRun.ExitCode != exitWrong || selfRun.ExitCode != hosted.ExitCode || selfRun.Error != hosted.Error || selfRun.Reason != hosted.Reason {
		t.Errorf("grant denied: self-run exit=%d reason=%q error=%q; hosted exit=%d reason=%q error=%q",
			selfRun.ExitCode, selfRun.Reason, selfRun.Error, hosted.ExitCode, hosted.Reason, hosted.Error)
	}
	for _, code := range []string{cloud.CodeUnavailable, cloud.CodeUnimplemented} {
		if doc := run(serverRouteFixture, &cloud.Error{Code: code}); doc.OK || doc.ExitCode != exitUndetermined {
			t.Errorf("%s: ok=%v exit=%d, want exit %d", code, doc.OK, doc.ExitCode, exitUndetermined)
		}
	}
	_, _, err := runDBQueryCmdStderr(t, "prod", "select 1", "--addr", "localhost:5432", "--confirm-env", "prod", "--reason", "ISS-1")
	if exitCodeForError(err) != exitWrong || err == nil || !strings.Contains(err.Error(), "--addr") {
		t.Errorf("--addr: err = %v, want exit 1", err)
	}
	if n := len(cs.Actions()); n != 0 {
		t.Errorf("forge called the cluster %d times: %v", n, cs.Actions())
	}
}

// Without a server route the port-forward is unchanged, and says on stderr
// that its grant and audit are advisory. The control plane is not asked.
func TestDBQueryExternalWithoutAServerRouteSaysSo(t *testing.T) {
	testkit.Slow(t, "execs git")
	cs := withFakeKube(t)
	server := &fakeQueryDatabase{reply: serverRouteReply}
	withHostedDB(t, server)
	withKCLFixture(t, fmt.Sprintf(externalFixture, "ledger", "ledger_ro"))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	out, errOut, err := runDBQueryCmdStderr(t, "prod", "select 1", "--json", "--confirm-env", "prod", "--reason", "ISS-1")
	// Nothing listens behind the tunnel, so the connection is what fails.
	if exitCodeForError(err) != exitUndetermined || err == nil || !strings.Contains(err.Error(), "cannot connect") {
		t.Fatalf("err = %v, want exit 2 from the tunnel", err)
	}
	var doc dbQueryDocument
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", jerr, out)
	}
	if doc.Scope == nil || doc.Scope.Transport != "port-forward" {
		t.Errorf("scope = %+v", doc.Scope)
	}
	if strings.Count(errOut, "no server query route") != 1 || !strings.Contains(errOut, "advisory") {
		t.Errorf("stderr = %q, want one note that the grant and audit are advisory", errOut)
	}
	if len(server.bodies) != 0 {
		t.Errorf("the control plane was asked: %v", server.bodies)
	}
	if len(cs.Actions()) == 0 {
		t.Error("the port-forward transport did not use the cluster")
	}
}
