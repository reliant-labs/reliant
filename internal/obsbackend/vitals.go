package obsbackend

import (
	"context"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// VitalsRequest is one `forge obs vitals` read: the p75 of each Core Web
// Vital per frontend, and a table of them grouped By route or release
// (obsquery.VitalsQuery), over Narrow's range and services.
type VitalsRequest struct {
	Narrow
	By    obsquery.VitalsBy
	Limit int
	// Class is whose measurements count; "" is obsquery.VitalsAll. Each
	// reading's BotSamples counts the bots' whatever the class.
	Class obsquery.VitalsClass
}

// VitalsResult is what a vitals read found: Totals per frontend, Rows per
// frontend and route or release. Truncated says Rows was cut at the limit.
type VitalsResult struct {
	Totals     []obsquery.VitalsRow
	Rows       []obsquery.VitalsRow
	Truncated  bool
	Statements []Statement
}

// Vitals reads an env's real-user Core Web Vitals through b's Query: the
// statements are sql panels over otel_traces, so the local ClickStack runs
// them as it runs `forge obs query --sql`, and the control plane's
// QueryPanel binds the env's scope and runs them on the org's tenant
// database. Neither backend needs a vitals-specific endpoint.
func Vitals(ctx context.Context, b Backend, req VitalsRequest) (VitalsResult, error) {
	if len(req.Filters) > 0 {
		return VitalsResult{}, Wrong("--filter does not apply to web vitals; narrow with --service")
	}
	limit := req.Limit
	if limit == 0 {
		limit = obsquery.DefaultVitalsLimit
	}
	sts, err := obsquery.VitalsQuery{By: req.By, Limit: limit, Class: req.Class, Range: req.Range.To.Sub(req.Range.From)}.Statements()
	if err != nil {
		return VitalsResult{}, compileErr(err)
	}
	var res VitalsResult
	for _, st := range sts {
		// The totals read every frontend; the table reads one row past its
		// limit so a cut table says so.
		lim := limit
		if st.Purpose == "totals" {
			lim = obsquery.MaxVitalsLimit
		}
		qr, err := b.Query(ctx, QueryRequest{Narrow: req.Narrow, SQL: st.SQL, Limit: lim})
		res.Statements = append(res.Statements, relabel(qr.Statements, "vitals "+st.Purpose)...)
		if err != nil {
			return res, err
		}
		if req.Explain {
			continue
		}
		rows := RowsOf(Result{Rows: qr.Rows})
		if st.Purpose == "totals" {
			res.Totals, err = obsquery.ParseVitalsTotals(rows)
		} else {
			res.Rows, err = obsquery.ParseVitalsTable(rows)
			res.Truncated = qr.Truncated
		}
		if err != nil {
			return res, Undetermined("reading the web vitals %s", st.Purpose).Cause(err)
		}
	}
	return res, nil
}
