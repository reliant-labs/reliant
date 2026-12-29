package obsbackend

import (
	"context"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// UptimeRequest is one `forge obs uptime` read: every check of the env and
// every incident that reaches Narrow's range.
type UptimeRequest struct {
	Narrow
	Check string
}

// UptimeResult is what an uptime read found: the Checks with known probes
// through the range's end (including lookback), and Incidents, newest first.
// ChecksTruncated and IncidentsTruncated say a list was cut at its maximum
// (obsquery.MaxUptimeChecks, obsquery.MaxUptimeIncidents).
type UptimeResult struct {
	Checks             []obsquery.UptimeCheck
	Incidents          []obsquery.UptimeIncident
	ChecksTruncated    bool
	IncidentsTruncated bool
	Statements         []Statement
}

// Uptime reads an env's uptime check results through b's Query: the prober's
// gauges are in the env's own telemetry (otel_metrics_gauge), and the
// statements are sql panels over them, so the local ClickStack runs them as
// it runs `forge obs query --sql`, and the control plane's QueryPanel binds
// the env's scope and runs them on the org's tenant database. Neither backend
// needs an uptime-specific endpoint.
func Uptime(ctx context.Context, b Backend, req UptimeRequest) (UptimeResult, error) {
	if len(req.Filters) > 0 {
		return UptimeResult{}, Wrong("--filter does not apply to uptime checks; narrow with --check")
	}
	if len(req.Services) > 0 {
		return UptimeResult{}, Wrong("--service does not apply to uptime checks; narrow with --check")
	}
	sts, err := obsquery.UptimeQuery{Range: req.Range.To.Sub(req.Range.From), Check: req.Check}.Statements()
	if err != nil {
		return UptimeResult{}, compileErr(err)
	}
	var res UptimeResult
	for _, st := range sts {
		lim := obsquery.MaxUptimeChecks
		if st.Purpose == "incidents" {
			lim = obsquery.MaxUptimeIncidents
		}
		qr, err := b.Query(ctx, QueryRequest{Narrow: req.Narrow, SQL: st.SQL, Limit: lim})
		res.Statements = append(res.Statements, relabel(qr.Statements, "uptime "+st.Purpose)...)
		if err != nil {
			return res, err
		}
		if req.Explain {
			continue
		}
		rows := RowsOf(Result{Rows: qr.Rows})
		if st.Purpose == "incidents" {
			res.Incidents, err = obsquery.ParseUptimeIncidents(rows)
			res.IncidentsTruncated = qr.Truncated
		} else {
			res.Checks, err = obsquery.ParseUptimeChecks(rows)
			res.ChecksTruncated = qr.Truncated
		}
		if err != nil {
			return res, Undetermined("reading the uptime %s", st.Purpose).Cause(err)
		}
	}
	return res, nil
}
