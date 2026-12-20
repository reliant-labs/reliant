package obsbackend

import (
	"context"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// ClientBuildsRequest reads a mobile app's builds (forge.ClientApp): Narrow's
// range, scoped to the app's service.
type ClientBuildsRequest struct {
	Narrow
	// App is the app's service.name.
	App string
	// Limit caps the builds returned, newest first.
	Limit int
}

// ClientBuildsResult is the app's builds, newest first, with their sessions,
// users, crashes and MetricKit exits (obsquery.ClientBuild).
type ClientBuildsResult struct {
	Builds     []obsquery.ClientBuild
	Truncated  bool
	Statements []Statement
}

// DefaultClientBuildsLimit and MaxClientBuildsLimit bound the builds a read
// returns.
const (
	DefaultClientBuildsLimit = 20
	MaxClientBuildsLimit     = 200
)

// ClientBuilds reads an app's builds through b's Query: obsquery's client
// statements are sql panels over the exporter's tables, so the local
// ClickStack runs them as it runs `forge obs query --sql`, and the control
// plane's QueryPanel binds the env's scope and runs them on the org's tenant
// database. Neither backend needs a client-specific endpoint.
func ClientBuilds(ctx context.Context, b Backend, req ClientBuildsRequest) (ClientBuildsResult, error) {
	if req.App == "" {
		return ClientBuildsResult{}, Wrong("name the app (its service.name)")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = DefaultClientBuildsLimit
	}
	if limit > MaxClientBuildsLimit {
		return ClientBuildsResult{}, Wrong("at most %d builds", MaxClientBuildsLimit)
	}
	n := req.Narrow
	n.Services = []string{req.App}
	var res ClientBuildsResult
	sessions, err := b.Query(ctx, QueryRequest{Narrow: n, SQL: obsquery.ClientBuildsSQL(), Limit: limit})
	res.Statements = append(res.Statements, relabel(sessions.Statements, "client builds: sessions")...)
	if err != nil {
		return res, err
	}
	exits, err := b.Query(ctx, QueryRequest{Narrow: n, SQL: obsquery.ClientExitsSQL(), Limit: limit})
	res.Statements = append(res.Statements, relabel(exits.Statements, "client builds: MetricKit exits")...)
	if err != nil {
		return res, err
	}
	if n.Explain {
		return res, nil
	}
	if res.Builds, err = obsquery.ParseClientBuilds(RowsOf(Result{Rows: sessions.Rows})); err != nil {
		return res, Undetermined("reading the app's sessions per build").Cause(err)
	}
	e, err := obsquery.ParseClientExits(RowsOf(Result{Rows: exits.Rows}))
	if err != nil {
		return res, Undetermined("reading the app's MetricKit exits per build").Cause(err)
	}
	res.Builds = obsquery.MergeClientExits(res.Builds, e)
	res.Truncated = sessions.Truncated || exits.Truncated
	if len(res.Builds) > limit {
		res.Builds, res.Truncated = res.Builds[:limit], true
	}
	return res, nil
}
