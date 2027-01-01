package cli

import (
	"errors"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

// readIssueForTest is factory.ReadIssueFunc: what `forge scaffold
// regression-test` reads. It prints nothing.
func readIssueForTest(cmd *cobra.Command, id, env string) (obsbackend.GetIssueResult, obsbackend.TraceResult, error) {
	var none obsbackend.TraceResult
	ctx, d := cmd.Context(), defaultObsDeps(cmd)
	var o obsCommon
	b, _, err := o.open(ctx, d, env, "issue")
	if err != nil {
		return obsbackend.GetIssueResult{}, none, err
	}
	r, err := issueReader(b)
	if err != nil {
		return obsbackend.GetIssueResult{}, none, err
	}
	now := d.Now().UTC()
	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-obsquery.MaxRangeTraces), To: now}}
	res, err := r.GetIssue(ctx, obsbackend.GetIssueRequest{Narrow: n, ID: id})
	if err != nil {
		return res, none, err
	}
	if res.LatestEvent == nil {
		// Older than the range: the events list reaches the issue's last one.
		evs, err := r.ListIssueEvents(ctx, obsbackend.ListIssueEventsRequest{Narrow: n, ID: res.Issue.ID, Limit: 1})
		if err != nil {
			return res, none, err
		}
		if len(evs.Events) > 0 {
			res.LatestEvent = &evs.Events[0]
		}
	}
	if res.LatestEvent == nil || res.LatestEvent.TraceID == "" {
		return res, none, nil
	}
	at := res.LatestEvent.Time
	tr, err := b.Trace(ctx, obsbackend.TraceRequest{
		Narrow: obsbackend.Narrow{Range: obsbackend.Range{From: at.Add(-24 * time.Hour), To: at.Add(24 * time.Hour)}}, TraceID: res.LatestEvent.TraceID,
	})
	var missing *obsbackend.Error
	if errors.As(err, &missing) && missing.Code == obsbackend.ExitWrong {
		return res, none, nil // sampled out, or past its retention
	}
	return res, tr, err
}
