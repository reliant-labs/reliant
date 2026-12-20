package cli

// `forge obs checkin <env> <name> [-- command...]` — a job reports that it ran.
//
// A forge.Heartbeat (Alerts.heartbeats) is a job forge does not run, or cannot
// see run: a pg_cron job, a GitHub Actions schedule, a nightly simulation. It
// checks in by sending one OTLP log record on the env's telemetry, and the
// generated HeartbeatMissed default (internal/obsdash/alerts.go,
// heartbeatSQL) fires while it is late or its newest check-in failed.
//
// The record goes where the app's own OTLP goes: OTEL_EXPORTER_OTLP_LOGS_ENDPOINT
// (a full URL), else OTEL_EXPORTER_OTLP_ENDPOINT + /v1/logs, with
// OTEL_EXPORTER_OTLP_(LOGS_)HEADERS. `forge obs init <env>` prints those
// variables for a monitoring-only env; `forge env up` sets them for its
// processes. No forge sign-in is needed, so a CI job needs only the ingest
// token it already sends telemetry with.
//
// With a command after --, it runs the command (stdin, stdout and stderr
// passed through), checks in ok when it exits 0 and error otherwise, and exits
// with the command's status: the check-in never changes a job's outcome, and a
// check-in that could not be sent is a warning on stderr.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsdash"
)

// checkinNameRE is forge.Heartbeat.name's pattern (kcl/schema.k).
var checkinNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)

// obsCheckinGetenv reads the OTLP variables. A seam: tests state them.
var obsCheckinGetenv = os.Getenv

// obsCheckinClient sends the record.
var obsCheckinClient = &http.Client{Timeout: 10 * time.Second}

type obsCheckinOpts struct {
	status  string
	message string
}

func newObsCheckinCmd() *cobra.Command {
	var o obsCheckinOpts
	cmd := &cobra.Command{
		Use:   "checkin <env> <name> [-- command [args...]]",
		Short: "Report that a scheduled job ran, for its forge.Heartbeat (run a command and report how it ended)",
		Long: `Send one check-in for the heartbeat <name> of <env>: an OTLP log record with
checkin.name=<name> and checkin.status=ok|error. A forge.Heartbeat declared on
the env's Alerts.heartbeats raises HeartbeatMissed while its job has not checked
in ok within every + grace, or its newest check-in is an error.

  ` + Name() + ` obs checkin prod nightly-recompute                  # ok
  ` + Name() + ` obs checkin prod nightly-recompute --status error --message "sync failed"
  ` + Name() + ` obs checkin prod balance-sims -- python sims.py     # runs it, reports its exit

With a command, it runs the command and checks in ok when it exits 0, error
otherwise (checkin.exit_code and checkin.duration_ms are recorded), then exits
with the command's own status. A check-in that cannot be sent is then a
warning on stderr, never the job's failure.

The record goes where the app's OTLP goes, from the standard variables:
OTEL_EXPORTER_OTLP_LOGS_ENDPOINT (a full URL) or OTEL_EXPORTER_OTLP_ENDPOINT
(+ /v1/logs), and OTEL_EXPORTER_OTLP_LOGS_HEADERS or OTEL_EXPORTER_OTLP_HEADERS
for the ingest token. ` + "`" + Name() + ` obs init <env>` + "`" + ` prints them; no sign-in is needed.
service.name is OTEL_SERVICE_NAME (default "checkin"); deployment.environment.name
is <env>.

Exit status (without a command): 0 sent; 1 a wrong request (a bad name or
status); 2 not sent (no endpoint configured, unreachable, refused).
Details and the raw record for curl or pg_cron: ` + Name() + ` skill load observability/heartbeats.`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			at := cmd.ArgsLenAtDash()
			if at >= 0 && at != 2 {
				return obsbackend.Wrong("usage: checkin <env> <name> [-- command...]: exactly <env> and <name> come before --")
			}
			if at < 0 && len(args) > 2 {
				return obsbackend.Wrong("checkin takes <env> and <name>; put a command to run after --")
			}
			var command []string
			if at == 2 {
				command = args[2:]
			}
			return runObsCheckin(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0], args[1], command, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.status, "status", obsdash.CheckinOK, "ok | error (without a command)")
	f.StringVar(&o.message, "message", "", "a line saying how the run went, recorded as the record's body")
	return cmd
}

func runObsCheckin(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, env, name string, command []string, o obsCheckinOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !checkinNameRE.MatchString(name) {
		return obsbackend.Wrong("heartbeat name %q must be lowercase letters, digits, '_', '.' and '-' (as forge.Heartbeat.name)", name)
	}
	if strings.TrimSpace(env) == "" {
		return obsbackend.Wrong("an env is required")
	}
	rec := checkinRecord{env: env, name: name, status: o.status, message: o.message}
	if len(command) == 0 {
		if o.status != obsdash.CheckinOK && o.status != obsdash.CheckinError {
			return obsbackend.Wrong("--status %q is not a check-in status; use ok or error", o.status)
		}
		if err := sendCheckin(ctx, rec, time.Now()); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "checked in %s %s: %s\n", env, name, rec.status)
		return nil
	}
	if o.status != obsdash.CheckinOK {
		return obsbackend.Wrong("--status is how a run without a command ended; with a command, its exit status says")
	}

	started := time.Now()
	c := exec.CommandContext(ctx, command[0], command[1:]...)
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
	runErr := c.Run()
	code := 0
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exitErr):
		code = exitErr.ExitCode()
		if code < 0 {
			code = 1 // killed by a signal
		}
	default:
		code = 127 // could not start, as a shell says
		fmt.Fprintf(stderr, "%s: %v\n", command[0], runErr)
	}
	rec.duration, rec.exitCode = time.Since(started), &code
	if code != 0 {
		rec.status = obsdash.CheckinError
	}
	if err := sendCheckin(ctx, rec, time.Now()); err != nil {
		fmt.Fprintf(stderr, "warning: the check-in of %s was not sent: %v\n", name, err)
	}
	if code != 0 {
		return exitCodeError{code: code, verdict: true, msg: fmt.Sprintf("%s exited %d", command[0], code)}
	}
	return nil
}

type checkinRecord struct {
	env, name, status, message string
	duration                   time.Duration
	exitCode                   *int
}

// checkinAttr is one OTLP/JSON KeyValue with a string or int value.
func checkinAttr(key string, v any) map[string]any {
	switch x := v.(type) {
	case int64:
		return map[string]any{"key": key, "value": map[string]any{"intValue": strconv.FormatInt(x, 10)}}
	default:
		return map[string]any{"key": key, "value": map[string]any{"stringValue": fmt.Sprint(x)}}
	}
}

// checkinBody is the OTLP/HTTP JSON ExportLogsServiceRequest of one check-in.
// An ok check-in is INFO and an error one WARN: a job that failed is the
// heartbeat's to report, not an issue of the code that logged it.
func checkinBody(r checkinRecord, at time.Time) ([]byte, error) {
	service := obsCheckinGetenv("OTEL_SERVICE_NAME")
	if service == "" {
		service = "checkin"
	}
	resource := []map[string]any{checkinAttr("service.name", service), checkinAttr("deployment.environment.name", r.env)}
	for _, kv := range strings.Split(obsCheckinGetenv("OTEL_RESOURCE_ATTRIBUTES"), ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
		if !ok || k == "" || k == "service.name" || k == "deployment.environment.name" {
			continue
		}
		if dv, err := url.QueryUnescape(v); err == nil {
			v = dv
		}
		resource = append(resource, checkinAttr(k, v))
	}
	attrs := []map[string]any{
		checkinAttr("event.name", "forge.checkin"),
		checkinAttr(obsdash.CheckinNameAttr, r.name),
		checkinAttr(obsdash.CheckinStatusAttr, r.status),
	}
	if r.exitCode != nil {
		attrs = append(attrs, checkinAttr("checkin.exit_code", int64(*r.exitCode)), checkinAttr("checkin.duration_ms", r.duration.Milliseconds()))
	}
	severity, text := 9, "INFO"
	if r.status == obsdash.CheckinError {
		severity, text = 13, "WARN"
	}
	body := r.message
	if body == "" {
		body = "forge.checkin " + r.name + " " + r.status
	}
	return json.Marshal(map[string]any{"resourceLogs": []any{map[string]any{
		"resource": map[string]any{"attributes": resource},
		"scopeLogs": []any{map[string]any{
			"scope": map[string]any{"name": "forge.checkin"},
			"logRecords": []any{map[string]any{
				"timeUnixNano":         strconv.FormatInt(at.UnixNano(), 10),
				"observedTimeUnixNano": strconv.FormatInt(at.UnixNano(), 10),
				"severityNumber":       severity,
				"severityText":         text,
				"body":                 map[string]any{"stringValue": body},
				"attributes":           attrs,
			}},
		}},
	}}})
}

// checkinEndpoint is the logs URL and headers, from the OTLP variables.
func checkinEndpoint() (string, map[string]string, error) {
	endpoint := obsCheckinGetenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT")
	if endpoint == "" {
		if base := obsCheckinGetenv("OTEL_EXPORTER_OTLP_ENDPOINT"); base != "" {
			endpoint = strings.TrimRight(base, "/") + "/v1/logs"
		}
	}
	if endpoint == "" {
		return "", nil, obsbackend.Undetermined("no OTLP endpoint: set OTEL_EXPORTER_OTLP_ENDPOINT (and OTEL_EXPORTER_OTLP_HEADERS for the ingest token) as the app's telemetry does").
			With("forge obs init <env>")
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", nil, obsbackend.Wrong("the OTLP logs endpoint %q is not an http(s) URL", endpoint)
	}
	raw := obsCheckinGetenv("OTEL_EXPORTER_OTLP_LOGS_HEADERS")
	if raw == "" {
		raw = obsCheckinGetenv("OTEL_EXPORTER_OTLP_HEADERS")
	}
	headers := map[string]string{}
	for _, kv := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		if dv, err := url.QueryUnescape(v); err == nil {
			v = dv
		}
		headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return endpoint, headers, nil
}

func sendCheckin(ctx context.Context, r checkinRecord, at time.Time) error {
	endpoint, headers, err := checkinEndpoint()
	if err != nil {
		return err
	}
	body, err := checkinBody(r, at)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return obsbackend.Wrong("the OTLP logs endpoint %q: %v", endpoint, err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := obsCheckinClient.Do(req)
	if err != nil {
		// The URL can carry no secret here; the headers, which do, are
		// never printed.
		return obsbackend.Undetermined("could not reach the OTLP logs endpoint %s", endpoint).Cause(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return obsbackend.Undetermined("the OTLP logs endpoint %s refused the check-in: HTTP %d %s", endpoint, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var result struct {
		PartialSuccess struct {
			RejectedLogRecords json.Number `json:"rejectedLogRecords"`
		} `json:"partialSuccess"`
	}
	// OTLP int64 fields may be JSON numbers or decimal strings. An empty
	// successful response is also accepted for existing ingest endpoints.
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil && !errors.Is(err, io.EOF) {
		return obsbackend.Undetermined("could not decode the OTLP logs response from %s", endpoint).Cause(err)
	}
	if n := result.PartialSuccess.RejectedLogRecords; n != "" {
		rejected, err := n.Int64()
		if err != nil {
			return obsbackend.Undetermined("invalid rejectedLogRecords in the OTLP logs response from %s", endpoint).Cause(err)
		}
		if rejected != 0 {
			return obsbackend.Undetermined("the OTLP logs endpoint %s rejected the check-in: rejectedLogRecords=%d", endpoint, rejected)
		}
	}
	return nil
}
