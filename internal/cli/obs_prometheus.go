package cli

// Opening an env's declared Prometheus-compatible read source
// (Observability.read.prometheus; docs/proposals/selfhosted-metrics.md): the
// operator's credential from the env var the declaration names, the env's
// release ledger for the promotion a check judges, and the namespaces its
// cluster workloads run in for restarts. The credential is read here, where
// the check runs, and goes nowhere but the source's Authorization header.

import (
	"context"
	"os"
	"time"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/promread"
	"github.com/reliant-labs/forge/pkg/release"
)

// openObsPrometheus builds the prometheus backend of env from its facts.
func openObsPrometheus(_ context.Context, env string, f obsbackend.Facts) (obsbackend.Backend, error) {
	if f.Read == nil || f.Read.Prometheus == nil {
		return nil, obsbackend.Undetermined("env %s declares no observability.read.prometheus", env)
	}
	src := *f.Read.Prometheus
	token := ""
	if src.TokenEnv != "" {
		if token = os.Getenv(src.TokenEnv); token == "" {
			return nil, obsbackend.Undetermined("env %s reads %s with the token in $%s (observability.read.prometheus.credential.token_env), which is not set here: export it, or run where it is (a CI secret)",
				env, f.Read.Host(), src.TokenEnv)
		}
	}
	c, err := promread.New(promread.Config{URL: src.URL, Token: token, Tenant: src.Tenant, UserAgent: "forge/" + buildinfo.Identity()})
	if err != nil {
		return nil, obsbackend.Wrong("observability.read.prometheus: %v", err)
	}
	return obsbackend.Prometheus{
		Env: env, Client: c, Source: src, Namespaces: f.Namespaces, FailOnExplicit: f.Read.FailOnExplicit,
		Promotions: func(ctx context.Context) ([]release.Promotion, error) {
			b, err := openReleasesBackend(ctx, env)
			if err != nil {
				return nil, err
			}
			d, err := b.Source.Load(ctx, env, time.Time{})
			return d.Promotions, err
		},
	}, nil
}
