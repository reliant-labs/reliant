package cluster

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestDropSecretLastApplied(t *testing.T) {
	const annotated = `{"apiVersion":"v1","kind":"List","items":[
	 {"apiVersion":"v1","kind":"Secret","metadata":{"name":"a","namespace":"prod","annotations":{"kubectl.kubernetes.io/last-applied-configuration":"VALUES"}}},
	 {"apiVersion":"v1","kind":"Secret","metadata":{"name":"b","namespace":"prod","annotations":{"note":"x"}}}]}`
	const secrets = "apiVersion: v1\nkind: Secret\nmetadata: {name: a}\n---\napiVersion: v1\nkind: Secret\nmetadata: {name: b}\n"

	drop := func(manifests, patchErr string) ([]string, error) {
		var calls []string
		run := func(_ context.Context, args []string, _ []byte) ([]byte, []byte, error) {
			calls = append(calls, strings.Join(args, " "))
			if args[0] == "get" {
				return []byte(annotated), nil, nil
			}
			if patchErr != "" {
				return nil, []byte(patchErr), errors.New("exit status 1")
			}
			return nil, nil, nil
		}
		err := dropSecretLastApplied(context.Background(), run, "prod", manifests)
		return calls, err
	}

	calls, err := drop(secrets, "")
	if err != nil || len(calls) != 2 || !strings.HasPrefix(calls[1], "patch secret a -n prod --type=merge -p ") {
		t.Errorf("want one read and one patch, of the annotated Secret alone: err %v calls %q", err, calls)
	}
	if strings.Contains(strings.Join(calls, "\n"), "VALUES") {
		t.Errorf("the annotation's value reached an argv: %q", calls)
	}
	if calls, err := drop("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n", ""); err != nil || len(calls) != 0 {
		t.Errorf("a stream with no Secret must cost nothing: err %v calls %q", err, calls)
	}
	if _, err := drop(secrets, `Error from server (Forbidden): no`); err == nil || !strings.Contains(err.Error(), "Secret/prod/a") {
		t.Errorf("a refused patch must fail the apply, naming the Secret: %v", err)
	}
	if _, err := drop(secrets, `Error from server (NotFound): secrets "a" not found`); err != nil {
		t.Errorf("a Secret deleted meanwhile has nothing to drop: %v", err)
	}
}
