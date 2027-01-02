// Copyright (c) 2027 Reliant Labs
package triggerspec

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// ListInbox and ListTriggers compile every activation's expressions on every
// call, so each place that compiles one reuses the program it made before.
// Compiling the expression below allocates about a thousand times.
//
// Not parallel: testing.AllocsPerRun counts the whole process.
func TestTriggerExpressionsAreCompiledOnce(t *testing.T) {
	const cond = `trigger.payload.data.issue.labels.exists(l, l.name == "bug" || l.name.startsWith("area:")) && trigger.payload.data.issue.number > 10`
	tmpl := "{{ " + cond + " }}"
	for name, compile := range map[string]func() error{
		"filter":        func() error { _, err := CompileFilter(cond); return err },
		"priority":      func() error { _, err := CompileConcurrencyPriority(cond + " ? 1 : 0"); return err },
		"min_free_disk": func() error { _, err := CompileMinFreeDisk(cond + ` ? "30GiB" : "100GiB"`); return err },
		"prompt":        func() error { return CompilePrompt(tmpl) },
		"check":         func() error { return CompileCheckTemplate(tmpl) },
		"dedupe_key":    func() error { return CompileDedupe(tmpl, "") },
		"key":           func() error { return CompileConcurrencyKey(tmpl) },
		"inputs": func() error {
			if errs := CompileInputs(map[string]string{"n": tmpl}); len(errs) > 0 {
				return errs[0]
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, compile())
			allocs := testing.AllocsPerRun(20, func() {
				if err := compile(); err != nil {
					t.Error(err)
				}
			})
			require.Less(t, allocs, 100.0, "an expression compiled before is compiled again")
		})
	}
}

// What an expression is refused with is the compiler's own text, every time.
func TestTriggerExpressionErrorsAreTheCompilers(t *testing.T) {
	t.Parallel()
	for _, expr := range []string{"trigger.payload.", "inputs.x == 1", "nosuch(trigger)"} {
		env, err := triggerEnv()
		require.NoError(t, err)
		_, issues := env.Compile(expr)
		require.Error(t, issues.Err(), expr)
		for range 2 {
			_, err := CompileFilter(expr)
			require.EqualError(t, err, "filter: "+issues.Err().Error())
			require.EqualError(t, CompilePrompt("{{ "+expr+" }}"), "prompt: {{ "+expr+" }}: "+issues.Err().Error())
		}
	}
}

// Every user's triggers share the compiled programs, so a program must carry
// nothing of the event it ran on: many events evaluated at once through the
// same expressions each get their own answer. Run it with -race.
func TestCompiledTriggerExpressionsHoldNoEvent(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for g := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- func() error {
				for i := range 50 {
					n := g*1000 + i
					secret := fmt.Sprintf("user-%d", n)
					scope := Scope{Trigger: map[string]any{"payload": map[string]any{"n": float64(n), "secret": secret, "open": n%2 == 0}}}
					filter, err := CompileFilter("trigger.payload.open && trigger.payload.secret.startsWith('user-')")
					if err != nil {
						return err
					}
					hit, err := filter.MatchScope(scope)
					if err != nil {
						return err
					}
					priority, err := CompileConcurrencyPriority("trigger.payload.n")
					if err != nil {
						return err
					}
					p, err := priority.Evaluate(scope)
					if err != nil {
						return err
					}
					inputs, err := EvaluateInputs(map[string]string{"who": "{{ trigger.payload.secret }}"}, scope)
					if err != nil {
						return err
					}
					if hit != (n%2 == 0) || p != int64(n) || inputs["who"] != secret {
						return fmt.Errorf("event %d got match %v, priority %d, input %v", n, hit, p, inputs["who"])
					}
				}
				return nil
			}()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}
