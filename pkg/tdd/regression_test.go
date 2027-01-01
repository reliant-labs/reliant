package tdd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/contractkit"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/tdd"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// failT records a failure instead of failing the real test.
type failT struct {
	testing.TB
	msg string
}

func (f *failT) Helper() {}
func (f *failT) Fatalf(format string, args ...any) {
	f.msg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func noServerFault(call func() error) string {
	ft := &failT{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		tdd.NoServerFault(ft, call)
	}()
	<-done
	return ft.msg
}

type pgError struct{ code string }

func (e *pgError) Error() string    { return "duplicate key jane@example.com" }
func (e *pgError) SQLState() string { return e.code }

func TestNoServerFault(t *testing.T) {
	var placeholder func() error
	testkit.Placeholder(&placeholder, "Deps.Notify")
	const here = "github.com/reliant-labs/forge/pkg/tdd_test.TestNoServerFault"
	db := &pgError{"23505"}
	var unset *pgError
	for name, tc := range map[string]struct {
		call func() error
		want string // a prefix; "" passes
	}{
		"success":           {func() error { return nil }, ""},
		"user error":        {func() error { return svcerr.NotFound("order") }, ""},
		"canceled":          {func() error { return fmt.Errorf("list: %w", context.Canceled) }, ""},
		"expected close":    {func() error { return svcerr.ExpectedClose(svcerr.Unavailable("idle"), "peer_idle") }, ""},
		"server fault":      {func() error { return svcerr.Wrap(svcerr.WithCause(svcerr.Internal("create failed"), db)) }, "server fault: origin=" + here},
		"its type and code": {func() error { return fmt.Errorf("create: %w", db) }, "server fault: origin=- type=*tdd_test.pgError sqlstate=23505"},
		"panic, nil":        {func() error { return errors.New(unset.code) }, "server fault: origin=" + here},
		"panic, text":       {func() error { panic("jane@example.com") }, "server fault: origin=" + here},
		"unset mock":        {func() error { return svcerr.Wrap(contractkit.MockNotSet("MockStore", "Get")) }, "not set up yet: MockStore.GetFunc not set"},
		"unset stub":        {func() error { return testkit.StubNotConfigured("StubStore", "Get") }, "not set up yet: StubStore.GetFunc not set"},
		"placeholder":       {placeholder, "not set up yet: Deps.Notify is a WithPlaceholderDeps placeholder"},
	} {
		got := noServerFault(tc.call)
		if (got == "") != (tc.want == "") || !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s: failed with %q, want %q", name, got, tc.want)
		}
		if strings.Contains(got, "jane") || strings.Contains(got, "\n") {
			t.Errorf("%s: want one line without the error's text, got %q", name, got)
		}
	}
	if got := noServerFault(func() error { panic("jane@example.com") }); !strings.HasSuffix(got, " type=string sqlstate=-") {
		t.Errorf("a panic's type: %q", got)
	}
}

// The reported type is the one production records for the same error, or a
// reproduced failure would not match its issue.
func TestNoServerFaultTypesLikeObserve(t *testing.T) {
	db := &pgError{"23505"}
	for _, err := range []error{
		db,
		fmt.Errorf("a: %w", fmt.Errorf("b: %w", db)),
		errors.Join(db, errors.New("second")),
		svcerr.Wrap(svcerr.WithCause(svcerr.Internal("failed"), db)),
		svcerr.Internal("bare"),
		errors.New("plain"),
	} {
		var buf bytes.Buffer
		slog.New(observe.NewLogHandler(slog.NewJSONHandler(&buf, nil), observe.Config{})).Error("rpc failed", "err", err)
		var rec map[string]any
		if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
			t.Fatal(err)
		}
		want, _ := rec[observe.LogKeyExceptionType].(string)
		if got := noServerFault(func() error { return err }); want == "" || !strings.Contains(got, " type="+want+" ") {
			t.Errorf("%v: %q, observe records type %q", err, got, want)
		}
	}
}
