package cli

// --wait's schedule against a control plane whose answers move with the
// clock: how many reads a window costs, and when each change is noticed
// (control-plane#6225: each read costs the org's shared ClickHouse quota
// about 17 queries).

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

// windowClockCaller answers some procedures from the harness clock, each reply
// made for the moment of the call, and records when each was read; every
// other procedure is seq's.
type windowClockCaller struct {
	seq   *seqCaller
	now   func() time.Time
	reply map[string]func(now time.Time) string

	mu    sync.Mutex
	reads map[string][]time.Time
}

func newWindowClockCaller(h *obsCheckHarness, reply map[string]func(time.Time) string) *windowClockCaller {
	return &windowClockCaller{
		seq:   &seqCaller{replies: map[string][]string{}},
		now:   func() time.Time { return h.now },
		reply: reply,
		reads: map[string][]time.Time{},
	}
}

func (c *windowClockCaller) Call(ctx context.Context, procedure string, req, out any) error {
	if f, ok := c.reply[procedure]; ok {
		now := c.now()
		c.mu.Lock()
		c.reads[procedure] = append(c.reads[procedure], now)
		c.mu.Unlock()
		c.seq.mu.Lock()
		c.seq.replies[procedure] = []string{f(now)}
		c.seq.mu.Unlock()
	}
	return c.seq.Call(ctx, procedure, req, out)
}

// healthReads are the GetReleaseHealth reads, as offsets from obsNow.
func (c *windowClockCaller) healthReads() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []time.Duration
	for _, at := range c.reads[procHealth] {
		out = append(out, at.Sub(obsNow))
	}
	return out
}

// windowReply is a control plane's answer at cpNow, its own clock, for a
// promotion that went live at p with a 15m after window: open (stopped at
// cpNow, INCONCLUSIVE, with findings) until p+15m, then complete and clean.
func windowReply(p, cpNow time.Time, findings string) string {
	end := p.Add(15 * time.Minute)
	complete := !end.After(cpNow)
	to, verdict := cpNow, "RELEASE_VERDICT_INCONCLUSIVE"
	if complete {
		to, verdict, findings = end, "RELEASE_VERDICT_PASS", ""
	}
	ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
	return fmt.Sprintf(`{
 "promotion":{"id":"promo-7","releaseVersion":"v2","gitCommit":"abc123","promotedAt":%q,"previousReleaseVersion":"v1","liveAt":%q},
 "before":{"start":%q,"end":%q},
 "after":{"start":%q,"end":%q},
 "afterComplete":%t,
 "services":[{"service":"api","before":{"requests":"900","errorRate":0.001,"p95Ms":100},"after":{"requests":"1000","errorRate":0.001,"p95Ms":100},"versionShare":1}],
 "verdict":%q,
 "findings":[%s],
 "thresholds":[{"name":"min_requests","value":"50","source":"default"},{"name":"window","value":"15m","source":"default"},{"name":"fail_on","value":"error_rate,new_issue","source":"release_shape"}]
}`, ts(p), ts(p), ts(p.Add(-15*time.Minute)), ts(p), ts(p), ts(to), complete, verdict, findings)
}

// A 15m window costs at most 17 reads (61 at a 15s poll), and the read that
// judges it lands within 5s of its end, whenever the check started.
func TestObsCheckWaitReadsAFifteenMinuteWindowAtMost17Times(t *testing.T) {
	for _, started := range []time.Duration{0, 7 * time.Second, 50 * time.Second, 14*time.Minute + 50*time.Second} {
		t.Run(fmt.Sprintf("started %s after the promotion", started), func(t *testing.T) {
			p := obsNow.Add(-started)
			h := newObsCheckHarness()
			c := newWindowClockCaller(h, map[string]func(time.Time) string{procHealth: func(now time.Time) string { return windowReply(p, now, "") }})
			out, errOut, err := h.run(t, cloudFacts(), c, nil, "check", "prod", "--wait", "--json")
			if err != nil {
				t.Fatalf("%v\n%s", err, errOut)
			}
			if doc := decode(t, out); doc["verdict"] != "PASS" {
				t.Fatalf("verdict = %v", doc["verdict"])
			}
			reads := c.healthReads()
			t.Logf("%d reads: %v", len(reads), reads)
			if len(reads) > 17 {
				t.Errorf("%d reads of a 15m window, want at most 17", len(reads))
			}
			end := 15*time.Minute - started
			if last := reads[len(reads)-1]; last < end || last > end+5*time.Second {
				t.Errorf("the judging read at +%s, want within 5s after the window's end at +%s", last, end)
			}
		})
	}
}

// --early-pass 8m: a read lands at the moment the pass can first apply.
func TestObsCheckWaitReadsWhenTheEarlyPassCanFirstApply(t *testing.T) {
	for _, started := range []time.Duration{0, 7 * time.Second} {
		t.Run(fmt.Sprintf("started %s after the promotion", started), func(t *testing.T) {
			p := obsNow.Add(-started)
			h := newObsCheckHarness()
			c := newWindowClockCaller(h, map[string]func(time.Time) string{procHealth: func(now time.Time) string { return windowReply(p, now, "") }})
			out, errOut, err := h.run(t, cloudFacts(), c, nil, "check", "prod", "--wait", "--early-pass", "8m", "--json")
			if err != nil {
				t.Fatalf("%v\n%s", err, errOut)
			}
			if doc := decode(t, out); doc["verdict"] != "PASS" || doc["early_pass"] == nil {
				t.Fatalf("verdict = %v early_pass = %v", doc["verdict"], doc["early_pass"])
			}
			reads := c.healthReads()
			t.Logf("%d reads: %v", len(reads), reads)
			if at := 8*time.Minute - started; reads[len(reads)-1] != at {
				t.Errorf("passed early at +%s, want at +%s, when 8m of the window is observed", reads[len(reads)-1], at)
			}
			if len(reads) > 10 {
				t.Errorf("%d reads to pass early at 8m, want at most 10", len(reads))
			}
		})
	}
}

// A finding that holds an early pass back and then clears: once the pass
// could apply the check reads every 30s, so the pass is noticed within 30s.
func TestObsCheckWaitNoticesALateEarlyPassWithin30s(t *testing.T) {
	p := obsNow
	clears := p.Add(10*time.Minute + 20*time.Second)
	h := newObsCheckHarness()
	c := newWindowClockCaller(h, map[string]func(time.Time) string{procHealth: func(now time.Time) string {
		if now.Before(clears) {
			return windowReply(p, now, latencyFinding)
		}
		return windowReply(p, now, "")
	}})
	out, errOut, err := h.run(t, cloudFacts(), c, nil, "check", "prod", "--wait", "--early-pass", "8m", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if doc := decode(t, out); doc["verdict"] != "PASS" || doc["early_pass"] == nil {
		t.Fatalf("verdict = %v early_pass = %v", doc["verdict"], doc["early_pass"])
	}
	reads := c.healthReads()
	if passed, by := reads[len(reads)-1], clears.Sub(obsNow); passed < by || passed > by+30*time.Second {
		t.Errorf("passed at +%s, want within 30s of the finding clearing at +%s", passed, by)
	}
	for i := 1; i < len(reads); i++ {
		if reads[i-1] >= 8*time.Minute && reads[i]-reads[i-1] != 30*time.Second {
			t.Errorf("reads %s apart after +%s, want 30s once the early pass could apply: %v", reads[i]-reads[i-1], reads[i-1], reads)
			break
		}
	}
}

// A promotion none of whose attempts has shipped has no window end to wake
// for: the check asks every minute, and notices the attempt that ships
// within one.
func TestObsCheckWaitNoticesAShippedReleaseWithinAMinute(t *testing.T) {
	ships := obsNow.Add(3*time.Minute + 10*time.Second)
	h := newObsCheckHarness()
	c := newWindowClockCaller(h, map[string]func(time.Time) string{
		procHealth: func(time.Time) string { return retriedPromotionReply(0.0005473453749315818) },
		procListGatesCheck: func(now time.Time) string {
			if now.Before(ships) {
				return unshippedGates
			}
			return retriedGates
		},
	})
	c.seq.replies[procGetIssueCheck] = []string{oldVersionIssue}
	out, errOut, err := h.run(t, cloudFacts(), c, nil, "check", "prod", "--wait", "--json")
	if got := exitCodeForError(err); got != 2 {
		t.Fatalf("exit = %d, want 2 (%v)\n%s", got, err, errOut)
	}
	if doc := decode(t, out); doc["reason_code"] != "window_not_live" {
		t.Errorf("reason_code = %v", doc["reason_code"])
	}
	for _, d := range h.slept {
		if d != time.Minute {
			t.Errorf("slept %v, want a minute each while no attempt shipped", h.slept)
			break
		}
	}
	if noticed, by := h.now.Sub(obsNow), ships.Sub(obsNow); noticed < by || noticed > by+time.Minute {
		t.Errorf("noticed the shipped attempt at +%s, want within a minute of +%s", noticed, by)
	}
}

// A control plane whose clock is behind ours keeps the window open past the
// end it states: the check reads at most once at the floor, then falls back
// to the ordinary interval rather than spinning.
func TestObsCheckWaitDoesNotSpinOnAnEndAlreadyPast(t *testing.T) {
	p := obsNow.Add(-15*time.Minute - 3*time.Second) // the window ends 3s before the first read
	const skew = 50 * time.Second
	h := newObsCheckHarness()
	c := newWindowClockCaller(h, map[string]func(time.Time) string{procHealth: func(now time.Time) string { return windowReply(p, now.Add(-skew), "") }})
	out, errOut, err := h.run(t, cloudFacts(), c, nil, "check", "prod", "--wait", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if doc := decode(t, out); doc["verdict"] != "PASS" {
		t.Fatalf("verdict = %v", doc["verdict"])
	}
	short := 0
	for _, d := range h.slept {
		if d < time.Minute {
			short++
		}
	}
	if short > 1 {
		t.Errorf("slept %v: %d sleeps under the ordinary minute, want at most one", h.slept, short)
	}
}

// Every window the 15s poll judged before --timeout is still judged, however
// late in --timeout it closes: the sleep is cut so the final read is made
// obsCheckFinalReadMargin (10s) before the deadline, where the 15s poll's
// last read, at a --timeout of whole 15s steps, was 15s before it. A control
// plane whose clock is behind closes the window later than the end it
// states, so no read at that end judges it: only the final read does.
func TestObsCheckWaitStillJudgesAWindowEndingInTheLastMinuteOfTimeout(t *testing.T) {
	for _, skew := range []time.Duration{0, 30 * time.Second} {
		for _, timeout := range []time.Duration{5 * time.Minute, 7*time.Minute + 30*time.Second, 14 * time.Minute} {
			for _, before := range []time.Duration{59 * time.Second, 45 * time.Second, 30 * time.Second, 16 * time.Second, 15 * time.Second, 12 * time.Second, 10 * time.Second} {
				t.Run(fmt.Sprintf("control plane %s behind, --timeout %s, the window closes %s before it", skew, timeout, before), func(t *testing.T) {
					closes := timeout - before
					p := obsNow.Add(closes - skew - 15*time.Minute)
					// The 15s poll read at 0, 15s, … while a read 15s on was
					// still before the deadline.
					var lastOld time.Duration
					for at := time.Duration(0); at < timeout; at += 15 * time.Second {
						lastOld = at
					}
					judgedOld := lastOld >= closes
					h := newObsCheckHarness()
					c := newWindowClockCaller(h, map[string]func(time.Time) string{procHealth: func(now time.Time) string { return windowReply(p, now.Add(-skew), "") }})
					_, errOut, err := h.run(t, cloudFacts(), c, nil, "check", "prod", "--wait", "--timeout", timeout.String(), "--json")
					judged := exitCodeForError(err) == 0
					if (judgedOld || before >= 10*time.Second) && !judged {
						t.Errorf("not judged (exit %d, judged by the 15s poll: %v); reads %v\n%s", exitCodeForError(err), judgedOld, c.healthReads(), errOut)
					}
				})
			}
		}
	}
}

// releaseReserveCaller refuses GetReleaseHealth while its clock is in
// [from, until) as control-plane#6264's release reserve does: rate_limited,
// Retry-After 60, "too many telemetry requests".
type releaseReserveCaller struct {
	*windowClockCaller
	from, until time.Time
}

func (c releaseReserveCaller) Call(ctx context.Context, procedure string, req, out any) error {
	if now := c.now(); procedure == procHealth && !now.Before(c.from) && now.Before(c.until) {
		return &cloud.Error{Code: cloud.CodeResourceExhausted, Reason: "rate_limited", Message: "too many telemetry requests",
			Header: http.Header{"Retry-After": {"60"}}}
	}
	return c.windowClockCaller.Call(ctx, procedure, req, out)
}

// A check refused mid-wait by the release reserve waits out its Retry-After
// and goes on to judge the window.
func TestObsCheckWaitOutlastsTheReleaseReserve(t *testing.T) {
	p := obsNow
	h := newObsCheckHarness()
	c := releaseReserveCaller{
		windowClockCaller: newWindowClockCaller(h, map[string]func(time.Time) string{procHealth: func(now time.Time) string { return windowReply(p, now, "") }}),
		from:              obsNow.Add(5 * time.Minute), until: obsNow.Add(6*time.Minute + 30*time.Second),
	}
	out, errOut, err := h.run(t, cloudFacts(), c, nil, "check", "prod", "--wait", "--json")
	if err != nil {
		t.Fatalf("exit = %d (%v)\n%s", exitCodeForError(err), err, errOut)
	}
	if doc := decode(t, out); doc["verdict"] != "PASS" {
		t.Fatalf("verdict = %v", doc["verdict"])
	}
	if n := strings.Count(errOut, "throttling this caller (rate_limited); asking again in 1m0s"); n != 2 {
		t.Errorf("%d waits of the Retry-After, want 2:\n%s", n, errOut)
	}
	if reads := c.healthReads(); len(reads) > 17 {
		t.Errorf("%d successful reads, want at most 17: %v", len(reads), reads)
	}
}
