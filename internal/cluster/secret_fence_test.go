package cluster

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKubectlCommandRefusesSecretReadsWhenFenced(t *testing.T) {
	fenced := WithSecretReadsFenced(context.Background(), "declared")
	for _, tc := range []struct {
		args   []string
		reads  bool
		stream string
	}{
		{args: []string{"--context", "p", "get", "secret", "a", "-o", "json"}, reads: true},
		{args: []string{"get", "-n", "x", "secrets", "-l", "a=b"}, reads: true},
		{args: []string{"get", "pods,secrets"}, reads: true},
		{args: []string{"get", "deployment/a", "secret/b"}, reads: true},
		{args: []string{"describe", "secret", "a"}, reads: true},
		{args: []string{"patch", "secret", "a", "--type=merge", "-p", "{}"}, reads: true},
		{args: []string{"wait", "--for=create", "secrets.v1./a"}, reads: true},
		{args: []string{"delete", "secret", "a"}, reads: true},
		{args: []string{"get", "--raw", "/api/v1/namespaces/x/secrets/a"}, reads: true},
		{args: []string{"delete", "secret", "a", "--wait=false"}},
		{args: []string{"get", "externalsecrets.external-secrets.io", "secrets"}},
		{args: []string{"get", "secretstore", "-n", "x"}},
		{args: []string{"get", "configmap", "secrets"}},
		{args: []string{"create", "-f", "-"}},
		{args: []string{"replace", "--raw", "/api/v1/namespaces/x/secrets/a", "-f", "-"}},
		{args: []string{"rollout", "status", "deployment/a"}},
	} {
		cmd := KubectlCommand(fenced, tc.args...)
		if got := errors.Is(cmd.Err, ErrSecretReadFenced); got != tc.reads {
			t.Errorf("kubectl %s: refused = %v, want %v", strings.Join(tc.args, " "), got, tc.reads)
		}
		if unfenced := KubectlCommand(context.Background(), tc.args...); errors.Is(unfenced.Err, ErrSecretReadFenced) {
			t.Errorf("kubectl %v was refused without a fence", tc.args)
		}
	}
	const stream = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c}\n---\napiVersion: v1\nkind: Secret\nmetadata: {name: s}\n"
	for _, verb := range []string{"apply", "get", "diff"} {
		if err := refuseSecretStream(fenced, []string{verb, "-f", "-"}, []byte(stream)); !errors.Is(err, ErrSecretReadFenced) {
			t.Errorf("%s -f - of a Secret: %v", verb, err)
		}
	}
	if err := refuseSecretStream(fenced, []string{"create", "-f", "-"}, []byte(stream)); err != nil {
		t.Errorf("create reads nothing: %v", err)
	}
}

func TestGuardSecretReads(t *testing.T) {
	var served []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served = append(served, r.Method+" "+r.URL.Path)
	}))
	defer srv.Close()
	client := &http.Client{Transport: GuardSecretReads(http.DefaultTransport)}
	fenced := WithSecretReadsFenced(context.Background(), "declared")
	for _, tc := range []struct {
		method, path string
		refused      bool
	}{
		{http.MethodGet, "/api/v1/namespaces/x/secrets/a", true},
		{http.MethodGet, "/api/v1/secrets", true},
		{http.MethodPatch, "/api/v1/namespaces/x/secrets/a", true},
		{http.MethodPost, "/api/v1/namespaces/x/secrets", false},
		{http.MethodGet, "/api/v1/namespaces/x/configmaps/secrets", false},
		{http.MethodGet, "/api/v1/namespaces/x/serviceaccounts/a", false},
	} {
		req, err := http.NewRequestWithContext(fenced, tc.method, srv.URL+tc.path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		if errors.Is(err, ErrSecretReadFenced) != tc.refused {
			t.Errorf("%s %s: err %v", tc.method, tc.path, err)
		}
	}
	if len(served) != 3 {
		t.Errorf("served %v", served)
	}
}

func TestApplySecretWithoutReading(t *testing.T) {
	const withValue = "apiVersion: v1\nkind: Secret\nmetadata: {name: a}\nstringData: {k: VALUE}\n"
	const empty = "apiVersion: v1\nkind: Secret\nmetadata: {name: a}\n"
	const shared = "apiVersion: v1\nkind: Secret\nmetadata: {name: a, annotations: {forge.dev/field-ownership: shared}}\nstringData: {k: VALUE}\n"
	apply := func(doc string, exists bool) ([]string, error) {
		var calls []string
		run := func(_ context.Context, args []string, _ []byte) ([]byte, []byte, error) {
			calls = append(calls, strings.Join(args, " "))
			if args[0] == "create" && exists {
				return nil, []byte(`Error from server (AlreadyExists): secrets "a" already exists`), errors.New("exit status 1")
			}
			return nil, nil, nil
		}
		err := applySecretWithoutReading(context.Background(), run, "prod", doc)
		return calls, err
	}
	for _, tc := range []struct {
		name, doc string
		exists    bool
		want      []string
	}{
		{"new", withValue, false, []string{"create -f - -n prod"}},
		{"existing", withValue, true, []string{"create -f - -n prod", "replace --raw /api/v1/namespaces/prod/secrets/a -f -"}},
		{"existing seed", empty, true, []string{"create -f - -n prod"}},
	} {
		calls, err := apply(tc.doc, tc.exists)
		if err != nil || strings.Join(calls, ";") != strings.Join(tc.want, ";") {
			t.Errorf("%s: calls %q err %v", tc.name, calls, err)
		}
	}
	if _, err := apply(shared, true); !errors.Is(err, ErrSecretReadFenced) {
		t.Errorf("a shared Secret must be refused, not overwritten: %v", err)
	}
}
