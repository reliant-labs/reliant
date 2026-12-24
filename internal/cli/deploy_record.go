package cli

// THE DEPLOY RECORD: how long each phase of one `forge env deploy` took, kept
// where a later deploy cannot erase it.
//
// A static site's deploy once took ten minutes and nothing said where they
// went: the state files are overwritten by every run and deploy.log held only
// npm's output, so the slow phase had to be reconstructed from file mtimes.
// Every writing deploy now records its phases as spans (the recorder `forge
// env up` and `forge env build` use, up_timings.go), and ends with:
//
//	stderr                               the phase table, with bytes moved
//	.forge/logs/<env>/deploys.jsonl      one JSON line per attempt, appended
//	.forge/logs/<env>/deploy.log         each phase's output and end line,
//	                                     appended (buildlog.OpenLog)
//	the --json document                  attempt_id and phases (additive)
//	the platform, signed in              one OTLP trace: a root span for the
//	                                     attempt, a child per phase
//	                                     (deploy_trace.go)
//
// Both files are append-only and rotate by size, never truncate. The JSON
// line is a public surface (forge.env.deploy.record/v1): fields are only ever
// added. FORGE_DEPLOY_TIMINGS=0 suppresses the table; the record is always
// written.
//
// The attempt id is minted here, before anything else, and is the id the
// control plane's deploy attempt is opened under (deploy_attempt.go), so the
// local line, the trace and the platform's own attempt row join on it.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/buildlog"
	"github.com/reliant-labs/forge/internal/deployredact"
)

const (
	// deployRecordSchema names the shape of one deploys.jsonl line.
	deployRecordSchema = "forge.env.deploy.record/v1"
	// deployRecordFile is the record's file name inside .forge/logs/<env>/.
	deployRecordFile = "deploys.jsonl"
)

// deployRecordMaxBytes is the size past which deploys.jsonl is rotated
// before a line is appended (deploys.jsonl.1, .2). A var so tests shrink it.
var deployRecordMaxBytes int64 = 16 << 20

// deployRecord is one line of .forge/logs/<env>/deploys.jsonl.
type deployRecord struct {
	Schema       string    `json:"schema"`
	AttemptID    string    `json:"attempt_id"`
	Env          string    `json:"env"`
	Release      string    `json:"release,omitempty"`
	Promotion    string    `json:"promotion,omitempty"`
	ForgeVersion string    `json:"forge_version"`
	StartedAt    time.Time `json:"started_at"`
	EndedAt      time.Time `json:"ended_at"`
	TotalMS      int64     `json:"total_ms"`
	// Status is ok, failed, queued or cancelled; ExitCode is the process's.
	Status   string `json:"status"`
	ExitCode int    `json:"exit_code"`
	Error    string `json:"error,omitempty"`
	// Phases are in start order, as in up-timings.jsonl: Name is the full
	// path ("build/cut/static-sites"), Parent the enclosing span's.
	Phases []upPhaseRecord `json:"phases"`
}

type deployRunCtxKey struct{}

// deployRun is one writing deploy's record while it runs. Nil-safe.
type deployRun struct {
	id, env string
	t       *upTimings
	quiet   bool      // FORGE_DEPLOY_TIMINGS=0
	table   io.Writer // where the table goes; nil is os.Stderr at the time

	mu      sync.Mutex
	log     io.Writer // deploy.log: the build session's, or the run's own
	own     *os.File
	restore []func()
}

// beginDeployRecord starts the record of a writing deploy, and arms ctx so
// every phase below it is timed. Previews (--explain, --dry-run, --plan)
// write nothing and record nothing.
func beginDeployRecord(ctx context.Context, env string, f deployCmdFlags) (context.Context, *deployRun) {
	if !deployWrites(f) {
		return ctx, nil
	}
	r := &deployRun{
		id:    newAttemptID(),
		env:   env,
		quiet: os.Getenv("FORGE_DEPLOY_TIMINGS") == "0",
	}
	// A deploy inside `forge env up` (none today) would keep up's recorder.
	if c, ok := upSpanFrom(ctx); ok {
		r.t = c.t
	} else {
		r.t = newUpTimings(nil)
		ctx = withUpTimings(ctx, r.t)
	}
	importHandoffSpan(r.t)
	return context.WithValue(ctx, deployRunCtxKey{}, r), r
}

func deployRunFrom(ctx context.Context) *deployRun {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(deployRunCtxKey{}).(*deployRun)
	return r
}

// attemptID is the run's attempt id, "" on nil.
func (r *deployRun) attemptID() string {
	if r == nil {
		return ""
	}
	return r.id
}

// beginDeployStage marks the deploy entering stage (noteDeployPhase).
func beginDeployStage(ctx context.Context, stage string) {
	if r := deployRunFrom(ctx); r != nil {
		r.t.beginStage(stage)
	}
}

// openLog points the record at deploy.log: the build session's when there is
// one, else a handle of its own (--verbose streams its steps, but its phases
// are still logged). It writes the attempt's header line, sends each phase's
// end line there, and tees this process's own output into it when that output
// is not a terminal (a terminal's reader already has it, and a pipe in front
// of a terminal changes what its children draw).
func (r *deployRun) openLog(session *buildlog.Session) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if session != nil {
		r.log = sessionWriter{session}
	} else if f, err := buildlog.OpenLog(deployLogPath(r.env)); err == nil {
		r.own, r.log = f, f
	}
	r.mu.Unlock()
	r.note(fmt.Sprintf("\n═══ deploy %s · env %s · forge %s · started %s\n",
		r.id, r.env, buildinfo.Version(), time.Now().UTC().Format(time.RFC3339)))
	r.t.mu.Lock()
	r.t.onEnd = r.notePhase
	r.t.mu.Unlock()
	r.tee(&os.Stdout)
	if os.Stderr != os.Stdout {
		r.tee(&os.Stderr)
	}
}

// sessionWriter writes through a build session, whole writes at a time.
type sessionWriter struct{ s *buildlog.Session }

func (w sessionWriter) Write(p []byte) (int, error) {
	w.s.Note(string(p))
	return len(p), nil
}

// note appends text to deploy.log. A claimable deploy's claim link and any
// credential this process holds never reach the file (deployredact.Text): the
// terminal is where the user reads them.
func (r *deployRun) note(text string) {
	text = deployredact.Text(text)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.log != nil {
		_, _ = io.WriteString(r.log, text)
	}
}

// notePhase is a phase's end line in deploy.log.
func (r *deployRun) notePhase(p upPhaseRecord) {
	line := fmt.Sprintf("── phase %s: %s (%s)", p.Name, p.Status, fmtUpDuration(p.DurationMS))
	if p.Target != "" {
		line += " target=" + p.Target
	}
	if c := phaseCountersText(p); c != "" {
		line += " " + c
	}
	if p.Error != "" {
		line += ": " + p.Error
	}
	r.note(line + "\n")
}

// tee copies what this process writes to *stream into deploy.log as well,
// whole lines at a time, when the stream is not a terminal.
func (r *deployRun) tee(stream **os.File) {
	orig := *stream
	if orig == nil || term.IsTerminal(int(orig.Fd())) { //nolint:gosec // a file descriptor fits in int
		return
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return
	}
	*stream = pw
	done := make(chan struct{})
	go func() {
		defer close(done)
		var partial []byte
		buf := make([]byte, 32*1024)
		for {
			n, rerr := pr.Read(buf)
			if n > 0 {
				_, _ = orig.Write(buf[:n])
				partial = append(partial, buf[:n]...)
				if i := strings.LastIndexByte(string(partial), '\n'); i >= 0 {
					r.note(string(partial[:i+1]))
					partial = append([]byte(nil), partial[i+1:]...)
				}
			}
			if rerr != nil {
				if len(partial) > 0 {
					r.note(string(partial) + "\n")
				}
				return
			}
		}
	}()
	r.restore = append(r.restore, func() {
		*stream = orig
		_ = pw.Close()
		<-done
		_ = pr.Close()
	})
}

// finish ends the run: closes its stages, appends the attempt's line to
// deploys.jsonl, prints the phase table, stops the tee, and sends the trace.
// Never fatal: a record that cannot be written is one line on stderr.
func (r *deployRun) finish(ctx context.Context, runErr error, attempt *deployAttempt) {
	if r == nil {
		return
	}
	r.t.mu.Lock()
	stage := r.t.stage
	r.t.mu.Unlock()
	stage.end(runErr)
	total, phases := r.t.finish()
	rec := r.record(ctx, runErr, attempt, total, phases)

	path := filepath.Join(projectDirForKCL(), upLogDir(r.env), deployRecordFile)
	werr := appendDeployRecord(path, rec)
	// The table goes to stderr as it is now, while the tees still run, so it
	// lands in deploy.log and in the attempt's captured output too.
	table := r.table
	if table == nil {
		table = os.Stderr
	}
	if shown, hidden := deployTablePhases(rec.Phases); !r.quiet && len(rec.Phases) > 0 {
		rel := filepath.Join(upLogDir(r.env), deployRecordFile)
		_, _ = fmt.Fprintf(table, "\n[deploy] timings — %s in %s (attempt %s; record: %s)\n",
			rec.Status, fmtUpDuration(rec.TotalMS), r.id, rel)
		printTimingsRows(table, shown)
		if hidden > 0 {
			more := "more "
			if len(shown) == 0 {
				more = ""
			}
			_, _ = fmt.Fprintf(table, "  (%d %sphases under %s each: in the record)\n", hidden, more, fmtUpDuration(deployTableMinMS))
		}
	}
	if werr != nil {
		_, _ = fmt.Fprintf(table, "[deploy] timings: %v\n", werr)
	}
	for i := len(r.restore) - 1; i >= 0; i-- {
		r.restore[i]()
	}
	r.restore = nil
	r.note(fmt.Sprintf("═══ deploy %s: %s in %s\n", r.id, rec.Status, fmtUpDuration(rec.TotalMS)))
	r.mu.Lock()
	if r.own != nil {
		_ = r.own.Close()
	}
	r.log, r.own = nil, nil
	r.mu.Unlock()

	if opened, _ := attempt.progress(); opened {
		exportDeployTrace(ctx, rec)
	}
}

// record is the run as its deploys.jsonl line.
func (r *deployRun) record(ctx context.Context, runErr error, attempt *deployAttempt, total time.Duration, phases []upPhaseRecord) deployRecord {
	outcome, code := attemptOutcomeOf(ctx, runErr)
	rec := deployRecord{
		Schema: deployRecordSchema, AttemptID: r.id, Env: r.env,
		ForgeVersion: buildinfo.Version(),
		StartedAt:    r.t.origin.UTC(), EndedAt: r.t.origin.Add(total).UTC(),
		TotalMS: total.Milliseconds(), Status: deployRecordStatus(outcome), ExitCode: code,
		Phases: phases,
	}
	if rec.Phases == nil {
		rec.Phases = []upPhaseRecord{}
	}
	if runErr != nil && outcome != attemptOutcomeSucceeded {
		rec.Error = deployredact.Text(upTimingsErrLine(runErr.Error()))
	}
	for i := range rec.Phases {
		rec.Phases[i].Error = deployredact.Text(rec.Phases[i].Error)
	}
	if o := deployOutcomeFrom(ctx); o != nil {
		o.mu.Lock()
		rec.Release = o.release
		o.mu.Unlock()
	}
	if attempt != nil {
		attempt.mu.Lock()
		rec.Release = emptyAs(rec.Release, attempt.release)
		rec.Promotion = attempt.promotion
		attempt.mu.Unlock()
	}
	return rec
}

// deployRecordStatus is an attempt outcome in the record's words.
func deployRecordStatus(outcome string) string {
	switch outcome {
	case attemptOutcomeSucceeded:
		return upSpanOK
	case attemptOutcomeQueued:
		return "queued"
	case attemptOutcomeCancelled:
		return "cancelled"
	default:
		return upSpanFailed
	}
}

// appendDeployRecord appends rec as one line, in one write under O_APPEND,
// rotating the file by size first.
func appendDeployRecord(path string, rec deployRecord) error {
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("record %s: %w", path, err)
	}
	if err := buildlog.RotateIfLarger(path, deployRecordMaxBytes); err != nil {
		return fmt.Errorf("record %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("record %s: %w", path, err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("record %s: %w", path, err)
	}
	return f.Close()
}

// deployTableMinMS is the shortest phase the table shows on its own: a
// deploy's table is read by people and agents alike, every line of it costs
// the agent, and a phase under a second is never where a slow deploy went.
const deployTableMinMS = 1000

// deployTablePhases is what the table shows: every phase that took at least
// deployTableMinMS or did not end ok, with the phases enclosing it, and how
// many it left out. The record keeps them all.
func deployTablePhases(phases []upPhaseRecord) (shown []upPhaseRecord, hidden int) {
	byName := make(map[string]upPhaseRecord, len(phases))
	for _, p := range phases {
		byName[p.Name] = p
	}
	keep := map[string]bool{}
	for _, p := range phases {
		if p.DurationMS < deployTableMinMS && p.Status == upSpanOK {
			continue
		}
		for name := p.Name; name != "" && !keep[name]; name = byName[name].Parent {
			keep[name] = true
		}
	}
	for _, p := range phases {
		if keep[p.Name] {
			shown = append(shown, p)
		} else {
			hidden++
		}
	}
	return shown, hidden
}

// phasesForReport is what the --json document carries: the spans so far.
func (r *deployRun) phasesForReport() []upPhaseRecord {
	if r == nil {
		return nil
	}
	return r.t.snapshot()
}

// phaseCountersText renders a phase's counters for a table row or a log
// line: sizes in MB with the rate over the phase's duration, counts plain.
func phaseCountersText(p upPhaseRecord) string {
	if len(p.Counters) == 0 {
		return ""
	}
	var parts []string
	for _, c := range []struct{ key, verb string }{
		{"bytes_downloaded", "downloaded"},
		{"bytes_pushed", "pushed"},
		{"bytes_packed", "packed"},
	} {
		n, ok := p.Counters[c.key]
		if !ok {
			continue
		}
		part := fmtBytes(n) + " " + c.verb
		if p.DurationMS > 0 && n > 0 {
			part += fmt.Sprintf(" (%s/s)", fmtBytes(n*1000/p.DurationMS))
		}
		parts = append(parts, part)
	}
	if n, ok := p.Counters["files"]; ok {
		parts = append(parts, fmt.Sprintf("%d files", n))
	}
	if n, ok := p.Counters["source_maps"]; ok {
		parts = append(parts, fmt.Sprintf("%d source maps", n))
	}
	return strings.Join(parts, ", ")
}

// fmtBytes renders a byte count for a person: B, KB, MB or GB (powers of
// 1024, one decimal).
func fmtBytes(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
}
