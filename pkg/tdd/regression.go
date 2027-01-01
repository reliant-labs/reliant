package tdd

import (
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// NoServerFault runs call and fails the test when it ends in a server fault:
// an error svcerr.Classify calls the server's, or a panic. A nil error and a
// user error (NotFound, InvalidArgument, …) both pass, so the test holds
// whichever of the two the fix answers with. It is what `forge scaffold
// regression-test` asserts; replace it with an assertion on the correct
// answer once that is known, because an error the fix merely swallows passes
// here too.
//
// The failure is one line, the same three facts production records for the
// issue, "-" for one that is not known:
//
//	server fault: origin=example.com/app/internal/billing.(*service).Charge type=*pgconn.PgError sqlstate=23505
//
// A call that ended because a generated mock had no answer, or a placeholder
// dependency was called, says "not set up yet: …" instead: it has reproduced
// nothing.
func NoServerFault(t testing.TB, call func() error) {
	t.Helper()
	origin, err := callRecovered(call)
	if err == nil {
		return
	}
	inner := innermost(err)
	if m := unsetMock.FindString(err.Error() + "\n" + inner.Error()); m != "" {
		t.Fatalf("not set up yet: %s; answer it so the call can reach the failure", m)
	}
	if origin == "" {
		if _, closed := svcerr.CloseReason(err); closed || svcerr.Classify(err) != svcerr.ClassServer {
			return
		}
		if st, ok := svcerr.StackOf(err); ok {
			origin = st.Origin.Function
		}
	}
	state := ""
	var pg interface{ SQLState() string }
	if errors.As(err, &pg) || errors.As(inner, &pg) {
		state = pg.SQLState()
	}
	typ := fmt.Sprintf("%T", inner)
	if p, ok := inner.(panicValue); ok {
		typ = fmt.Sprintf("%T", p.v)
	}
	t.Fatalf("server fault: origin=%s type=%s sqlstate=%s", orUnknown(origin), typ, orUnknown(state))
}

// unsetMock matches contractkit.MockNotSet, testkit.StubNotConfigured and the
// panic of a func testkit.Placeholder made.
var unsetMock = regexp.MustCompile(`\w+\.\w+Func not set|Deps\.\w+ is a WithPlaceholderDeps placeholder`)

func orUnknown(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// callRecovered runs call. A panic comes back as an error, with the function
// that panicked; origin is "" for an error call returned.
func callRecovered(call func() error) (origin string, err error) {
	defer func() {
		switch r := recover().(type) {
		case nil: // returned, or t.FailNow is unwinding the goroutine
		case error:
			origin, err = panicOrigin(), r
		default:
			origin, err = panicOrigin(), panicValue{r}
		}
	}()
	return "", call()
}

// panicValue is a panic whose value was not an error.
type panicValue struct{ v any }

func (p panicValue) Error() string { return fmt.Sprint(p.v) }

// panicOrigin is the first function above runtime.gopanic that is not the
// runtime's own, as observe.LogPanic picks an issue's call site.
func panicOrigin() string {
	var pcs [64]uintptr
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs[:])])
	for panicking := false; ; {
		f, more := frames.Next()
		if panicking && !strings.HasPrefix(f.Function, "runtime.") {
			return f.Function
		}
		panicking = panicking || f.Function == "runtime.gopanic"
		if !more {
			return "-"
		}
	}
}

// innermost is the error an issue is typed by: pkg/observe's innermostError,
// which TestNoServerFaultTypesLikeObserve holds this to.
func innermost(err error) error {
	if cause := svcerr.Cause(err); cause != nil {
		err = cause
	}
	for {
		var next error
		switch u := err.(type) {
		case interface{ Unwrap() error }:
			next = u.Unwrap()
		case interface{ Unwrap() []error }:
			if errs := u.Unwrap(); len(errs) > 0 {
				next = errs[0]
			}
		}
		if next == nil {
			return err
		}
		err = next
	}
}
