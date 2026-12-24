//go:build unix

package light_tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What keeps the tool-choice evaluation (tool_choice_eval_test.go) from
// harming anyone else. The dev gateway asks Google in prod's project, so its
// quota is prod's: on 2026-12-24 evaluations at up to 30 conversations at once
// drew 1,989 refusals in an hour and cost $64, each run within its own cap.
// This file is outside the voiceeval tag so that the gate tests it.
const (
	// evalConcurrency is how many conversations run at once by default.
	evalConcurrency = 2
	// evalDayBudget is what all runs on this machine may spend in 24 hours, in
	// dollars, by default. One pass over every case costs about $7 on Haiku.
	evalDayBudget = 10.0
	// evalAttempts is how often one request is tried.
	evalAttempts = 3
	// evalRefusals is how many 429s end the run: the quota is shared, so a
	// refusal here may be one in prod.
	evalRefusals = 5
)

// errNotRun is why a conversation has no result: the model gave no answer to
// judge, which is no wrong answer.
var errNotRun = errors.New("not run")

// evalLimits holds one run to the limits above.
type evalLimits struct {
	ledger   string // a line "<unix time> <dollars>" for every answer
	budget   float64
	attempts int
	refusals int
	wait     time.Duration // before the second attempt, doubled for each after

	mu      sync.Mutex
	refused int
	spent   float64 // in the last 24 hours, this run's included
	stopped error
}

// newEvalLimits reads what was spent in the last 24 hours and takes the lock
// that lets one evaluation run at a time on this machine.
func newEvalLimits(dir string, budget float64) (l *evalLimits, release func(), err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, nil, errors.Join(fmt.Errorf("another voice evaluation is running on this machine (%s): %w", lock.Name(), err), lock.Close())
	}
	l = &evalLimits{ledger: filepath.Join(dir, "spend"), budget: budget, attempts: evalAttempts, refusals: evalRefusals, wait: 15 * time.Second}
	raw, err := os.ReadFile(l.ledger)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, errors.Join(err, lock.Close())
	}
	since := time.Now().Add(-24 * time.Hour).Unix()
	for line := range strings.Lines(string(raw)) {
		var at int64
		var cost float64
		if _, err := fmt.Sscanf(line, "%d %g", &at, &cost); err != nil {
			return nil, nil, errors.Join(fmt.Errorf("unreadable line %q in %s", line, l.ledger), lock.Close())
		}
		if at >= since {
			l.spent += cost
		}
	}
	if l.spent >= budget {
		return nil, nil, errors.Join(fmt.Errorf("evaluations on this machine spent $%.2f of $%.2f in the last 24 hours (%s)", l.spent, budget, l.ledger), lock.Close())
	}
	return l, func() { _ = lock.Close() }, nil
}

// stop ends the run: nothing is asked after it.
func (l *evalLimits) stop(format string, a ...any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped == nil {
		l.stopped = fmt.Errorf("%w: %s", errNotRun, fmt.Sprintf(format, a...))
	}
	return l.stopped
}

// over is why the run has ended, nil while it has not.
func (l *evalLimits) over() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stopped
}

// paid records what an answer cost, and ends the run at the budget.
func (l *evalLimits) paid(header http.Header) error {
	cost, err := strconv.ParseFloat(header.Get("x-litellm-response-cost"), 64)
	if err != nil {
		return l.stop("the gateway does not say what an answer costs, so the budget cannot hold")
	}
	l.mu.Lock()
	l.spent += cost
	spent := l.spent
	f, err := os.OpenFile(l.ledger, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = fmt.Fprintf(f, "%d %g\n", time.Now().Unix(), cost)
		err = errors.Join(err, f.Close())
	}
	l.mu.Unlock()
	if err != nil {
		return l.stop("could not record the cost: %v", err)
	}
	if spent >= l.budget {
		_ = l.stop("the budget of $%.2f in 24 hours is spent", l.budget)
	}
	return nil
}

// send posts body to url and gives the answer's bytes. Every error is
// errNotRun.
func (l *evalLimits) send(url, key string, body []byte) ([]byte, error) {
	var last error
	for attempt := range l.attempts {
		if attempt > 0 {
			time.Sleep(l.wait << (attempt - 1))
		}
		if err := l.over(); err != nil {
			return nil, err
		}
		status, header, raw, err := evalPost(url, key, body)
		text := clip(oneLineOf(raw), 300)
		switch {
		case err != nil:
			last = fmt.Errorf("%w: %w", errNotRun, err)
		case status == http.StatusOK:
			return raw, l.paid(header)
		case strings.Contains(text, "budget_exceeded"):
			return nil, l.stop("the key's budget is spent")
		case status == http.StatusTooManyRequests:
			last = fmt.Errorf("%w: quota refused (429)", errNotRun)
			l.mu.Lock()
			l.refused++
			tooMany := l.refused >= l.refusals
			l.mu.Unlock()
			if tooMany {
				return nil, l.stop("the quota refused %d requests (429)", l.refusals)
			}
		case status >= 500:
			last = fmt.Errorf("%w: HTTP %d: %s", errNotRun, status, text)
		default:
			return nil, fmt.Errorf("%w: HTTP %d: %s", errNotRun, status, text)
		}
	}
	return nil, last
}

func evalPost(url, key string, body []byte) (status int, header http.Header, raw []byte, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(url, "/")+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	raw, err = io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, raw, err
}

func oneLineOf(raw []byte) string { return strings.Join(strings.Fields(string(raw)), " ") }

// fakeGateway answers each request with the next of statuses, then with the
// last one, at 40 cents an answer.
func fakeGateway(t *testing.T, statuses ...int) (url string, asked func() int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		status := statuses[min(n, len(statuses)-1)]
		n++
		mu.Unlock()
		w.Header().Set("x-litellm-response-cost", "0.4")
		w.WriteHeader(status)
		kind := "answer"
		if status == http.StatusUnprocessableEntity {
			kind = "budget_exceeded"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"type": kind})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func limitsIn(t *testing.T, dir string, budget float64) (*evalLimits, func()) {
	t.Helper()
	l, release, err := newEvalLimits(dir, budget)
	require.NoError(t, err)
	l.wait = time.Millisecond
	return l, release
}

func TestEvalLimits_RepeatedRefusalsEndTheRun(t *testing.T) {
	url, asked := fakeGateway(t, http.StatusTooManyRequests)
	l, release := limitsIn(t, t.TempDir(), 1)
	defer release()
	for range 10 {
		_, err := l.send(url, "k", nil)
		require.ErrorIs(t, err, errNotRun)
	}
	assert.Equal(t, evalRefusals, asked(), "nothing is asked once the run has ended")
	assert.ErrorContains(t, l.over(), "429")
}

func TestEvalLimits_OneRefusalIsTriedAgain(t *testing.T) {
	url, asked := fakeGateway(t, http.StatusTooManyRequests, http.StatusOK)
	l, release := limitsIn(t, t.TempDir(), 1)
	defer release()
	_, err := l.send(url, "k", nil)
	require.NoError(t, err)
	assert.Equal(t, 2, asked())
	assert.NoError(t, l.over())
}

func TestEvalLimits_ASpentKeyEndsTheRunAtOnce(t *testing.T) {
	url, asked := fakeGateway(t, http.StatusUnprocessableEntity)
	l, release := limitsIn(t, t.TempDir(), 1)
	defer release()
	for range 3 {
		_, err := l.send(url, "k", nil)
		require.ErrorIs(t, err, errNotRun)
	}
	assert.Equal(t, 1, asked())
}

func TestEvalLimits_TheBudgetHoldsAcrossRuns(t *testing.T) {
	url, asked := fakeGateway(t, http.StatusOK)
	dir := t.TempDir()
	// Spent two days ago: no longer counted.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "spend"), fmt.Appendf(nil, "%d 50\n", time.Now().Add(-48*time.Hour).Unix()), 0o600))

	first, release := limitsIn(t, dir, 1)
	_, err := first.send(url, "k", nil)
	require.NoError(t, err)
	release()

	second, release := limitsIn(t, dir, 1)
	for range 2 {
		_, err = second.send(url, "k", nil)
		require.NoError(t, err, "the answer that reaches the budget was paid for, and counts")
	}
	_, err = second.send(url, "k", nil)
	require.ErrorIs(t, err, errNotRun)
	assert.Equal(t, 3, asked())
	release()

	_, _, err = newEvalLimits(dir, 1)
	assert.ErrorContains(t, err, "spent $1.20 of $1.00")
}

func TestEvalLimits_OneRunAtATime(t *testing.T) {
	dir := t.TempDir()
	_, release := limitsIn(t, dir, 1)
	_, _, err := newEvalLimits(dir, 1)
	require.ErrorContains(t, err, "another voice evaluation is running")
	release()
	_, release = limitsIn(t, dir, 1)
	release()
}
