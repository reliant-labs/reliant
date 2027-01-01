package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
)

var errEnvDeletionCode = &cloud.Error{Code: cloud.CodeFailedPrecondition, Reason: reasonEnvDeletionStepUpRequired,
	Message: `environment "prod" is protected`}

// protectedEnv is a control plane that asks for a code before the first delete.
func protectedEnv() *fakeAppCaller {
	return &fakeAppCaller{
		seq: map[string][]error{"DeleteEnvironment": {errEnvDeletionCode, nil}},
		replies: map[string]string{
			"ListDeployments":                twoDeployments,
			"BeginEnvironmentDeletionStepUp": `{"sentTo":"a***@acme.dev","expiresAt":"2027-01-02T10:00:00Z"}`,
		},
	}
}

// The code is asked for once the control plane wants it, and the same delete,
// data choice included, is sent again.
func TestEnvDelete_AsksForTheCodeOfAProtectedEnv(t *testing.T) {
	f := protectedEnv()
	var out bytes.Buffer
	err := runEnvDelete(context.Background(), f, "env_1", "prod",
		envDeleteOptions{Yes: true, KeepData: true, Interactive: true}, strings.NewReader("ABCDE FGHJK\n"), &out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	dels := f.called("DeleteEnvironment")
	if len(dels) != 2 || dels[0].req["keepData"] != true || dels[1].req["keepData"] != true {
		t.Errorf("deletes = %+v, want the same one twice, data kept", dels)
	}
	if b := f.called("BeginEnvironmentDeletionStepUp"); len(b) != 1 || b[0].req["environmentId"] != "env_1" {
		t.Errorf("begin = %+v", b)
	}
	if c := f.called("CompleteEnvironmentDeletionStepUp"); len(c) != 1 || c[0].req["environmentId"] != "env_1" || c[0].req["code"] != "ABCDEFGHJK" {
		t.Errorf("complete = %+v", c)
	}
	for _, want := range []string{"a***@acme.dev", "2027-01-02 10:00 UTC", "Deleted env prod"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

// A person types the name and then the code into one terminal: the first prompt
// leaves the code's line unread.
func TestEnvDelete_TheNameThenTheCode(t *testing.T) {
	f := protectedEnv()
	terminal := struct{ io.Reader }{strings.NewReader("prod\nABCDE FGHJK\n")}
	if err := runEnvDelete(context.Background(), f, "env_1", "prod", envDeleteOptions{Interactive: true}, terminal, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if c := f.called("CompleteEnvironmentDeletionStepUp"); len(c) != 1 || c[0].req["code"] != "ABCDEFGHJK" {
		t.Errorf("complete = %+v", c)
	}
}

// With no terminal the run stops with exit 9 and the command that finishes it;
// that run redeems the code it is given and asks for no other.
func TestEnvDelete_WithoutATerminalNamesTheCommand(t *testing.T) {
	f := protectedEnv()
	err := runEnvDelete(context.Background(), f, "env_1", "prod", envDeleteOptions{Yes: true, KeepData: true}, strings.NewReader(""), &bytes.Buffer{})
	var pending *envDeletionCodePending
	if !errors.As(err, &pending) || pending.ExitCode() != exitNeedsHuman {
		t.Fatalf("err = %v, want one that exits %d", err, exitNeedsHuman)
	}
	if want := " env delete prod --keep-data --yes --code-stdin"; !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal lacks %q:\n%v", want, err)
	}
	if n := len(f.called("DeleteEnvironment")); n != 1 {
		t.Errorf("%d deletes, want the refused one only", n)
	}

	f = protectedEnv()
	if err := runEnvDelete(context.Background(), f, "env_1", "prod", envDeleteOptions{Yes: true, Code: "ABCDEFGHJK"}, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(f.called("BeginEnvironmentDeletionStepUp")) != 0 || len(f.called("DeleteEnvironment")) != 2 {
		t.Errorf("calls = %+v", f.calls)
	}
}

// Nothing is deleted when the code is wrong or missing, or cannot be sent, and
// a refused code is not printed.
func TestEnvDelete_NoCodeDeletesNothing(t *testing.T) {
	wrong := &cloud.Error{Code: cloud.CodePermissionDenied, Message: "the code ABCDEFGHJK is not valid"}
	for name, tc := range map[string]struct {
		errs  map[string]error
		stdin string
		want  string
	}{
		"wrong": {map[string]error{"CompleteEnvironmentDeletionStepUp": wrong}, "ABCDEFGHJK\n", "[redacted]"},
		"none":  {nil, "\n", "no code was entered"},
		"not an admin": {map[string]error{"BeginEnvironmentDeletionStepUp": &cloud.Error{Code: cloud.CodePermissionDenied,
			Message: "needs an org owner or admin"}}, "", "needs an org owner or admin"},
	} {
		t.Run(name, func(t *testing.T) {
			f := protectedEnv()
			f.errs = tc.errs
			err := runEnvDelete(context.Background(), f, "env_1", "prod", envDeleteOptions{Yes: true, Interactive: true}, strings.NewReader(tc.stdin), &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "ABCDEFGHJK") {
				t.Errorf("err = %v, want %q and no code", err, tc.want)
			}
			if n := len(f.called("DeleteEnvironment")); n != 1 {
				t.Errorf("%d deletes, want the refused one only", n)
			}
		})
	}
}

// A code sent a moment ago is the one to enter, and any other refusal asks for
// no code.
func TestEnvDelete_CodeSentAMomentAgoAndOtherRefusals(t *testing.T) {
	f := protectedEnv()
	f.errs = map[string]error{"BeginEnvironmentDeletionStepUp": &cloud.Error{Code: cloud.CodeResourceExhausted, Message: "too soon"}}
	if err := runEnvDelete(context.Background(), f, "env_1", "prod", envDeleteOptions{Yes: true, Interactive: true}, strings.NewReader("ABCDEFGHJK\n"), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	f = protectedEnv()
	f.seq = nil
	f.errs = map[string]error{"DeleteEnvironment": &cloud.Error{Code: cloud.CodeFailedPrecondition, Reason: "environment_frozen", Message: "frozen until Monday"}}
	err := runEnvDelete(context.Background(), f, "env_1", "prod", envDeleteOptions{Yes: true, Interactive: true}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "frozen until Monday") || len(f.called("BeginEnvironmentDeletionStepUp")) != 0 {
		t.Errorf("err = %v, calls = %+v", err, f.calls)
	}
}

// An env with other deployments once the code is typed is not deleted, and
// the code is left unused.
func TestEnvDelete_StopsWhenTheEnvChangedWhileTheCodeWasRead(t *testing.T) {
	f := &changingEnv{fakeAppCaller: protectedEnv(), after: `{"deployments":[{"id":"dep_api","name":"api"},{"id":"dep_db","name":"orders"}]}`}
	err := runEnvDelete(context.Background(), f, "env_1", "prod", envDeleteOptions{Yes: true, Interactive: true}, strings.NewReader("ABCDEFGHJK\n"), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Fatalf("err = %v, want one that says the env changed", err)
	}
	if len(f.called("CompleteEnvironmentDeletionStepUp")) != 0 || len(f.called("DeleteEnvironment")) != 1 {
		t.Errorf("calls = %+v", f.calls)
	}
}

// changingEnv lists after's deployments once a code was asked for.
type changingEnv struct {
	*fakeAppCaller
	after string
}

func (f *changingEnv) Call(ctx context.Context, proc string, req, out any) error {
	if proc == procBeginEnvDeletionStepUp {
		f.replies["ListDeployments"] = f.after
	}
	return f.fakeAppCaller.Call(ctx, proc, req, out)
}

// The code goes in on stdin alone, and comes out nowhere: not in the output,
// not in the error, whether the control plane takes it or repeats it.
func TestEnvDelete_TheCodeIsNeverPrintedOrAnArgument(t *testing.T) {
	const code = "ABCDEFGHJK"
	cmd := newEnvDeleteCmd()
	if f := cmd.Flags().Lookup("code-stdin"); f == nil || f.Value.Type() != "bool" || cmd.Flags().Lookup("code") != nil {
		t.Error("the code must have no flag that takes it")
	}
	expired := &cloud.Error{Code: cloud.CodePermissionDenied, Message: "the code " + code + " has expired"}
	down := &cloud.Error{Code: cloud.CodeUnavailable, Message: "upstream said " + code}
	for name, tc := range map[string]struct {
		refusal error
		want    string
	}{
		"accepted": {nil, ""},
		"expired":  {expired, "it emails a new code"},
		"outage":   {down, "could not be confirmed"},
	} {
		for _, typed := range []bool{true, false} {
			f := protectedEnv()
			if tc.refusal != nil {
				f.errs = map[string]error{"CompleteEnvironmentDeletionStepUp": tc.refusal}
			}
			opts, stdin := envDeleteOptions{Yes: true, Code: code}, ""
			if typed {
				opts, stdin = envDeleteOptions{Yes: true, Interactive: true}, code+"\n"
			}
			var out bytes.Buffer
			said := ""
			err := runEnvDelete(context.Background(), f, "env_1", "prod", opts, strings.NewReader(stdin), &out)
			if err != nil {
				said = err.Error()
			}
			if (err == nil) != (tc.refusal == nil) || !strings.Contains(said, tc.want) {
				t.Errorf("%s, typed %v: err = %v, want %q", name, typed, err, tc.want)
			}
			if strings.Contains(out.String()+said, code) {
				t.Errorf("%s, typed %v: the code was printed:\n%s\n%s", name, typed, out.String(), said)
			}
			if n := len(f.called("DeleteEnvironment")); tc.refusal != nil && n != 1 {
				t.Errorf("%s, typed %v: %d deletes, want the refused one only", name, typed, n)
			}
		}
	}
}

func TestReadStepUpCode(t *testing.T) {
	for in, want := range map[string]string{
		"ABCDE FGHJK\n": "ABCDEFGHJK", " ABCDEFGHJK \r\nnext": "ABCDEFGHJK", "ABCDEFGHJK": "ABCDEFGHJK", "\n": "", "": "",
	} {
		r := strings.NewReader(in)
		if got, err := readStepUpCode(r); err != nil || got != want {
			t.Errorf("readStepUpCode(%q) = %q, %v; want %q", in, got, err, want)
		}
		if _, rest, _ := strings.Cut(in, "\n"); r.Len() != len(rest) {
			t.Errorf("readStepUpCode(%q) left %d bytes, want %d", in, r.Len(), len(rest))
		}
	}
}
