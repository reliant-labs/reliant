package app

import (
	"log/slog"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/store"
)

// SecretExecResolverDeps are what NewSecretExecResolver reads.
type SecretExecResolverDeps struct {
	DB           *db.Repo
	ControlPlane *configv1.ControlPlaneConfig
	Worker       *configv1.WorkerConfig
	Logger       *slog.Logger
}

// NewSecretExecResolver is the worker's resolver for run_with_secrets: one
// ticket per approval, then one call to the control plane's resolve-exec
// route, over the same private hop and trust as hosted HTTP actions. It is
// nil (the tool is not offered) without a hosted-actions URL, which is every
// self-hosted worker, and nil with a warning when the signer is missing or
// the URL is refused: a bad configuration degrades the feature, never
// startup. It is deliberately uninstrumented (secretexec.Client).
//
//forge:optional-component: secrets are resolved by the control plane; a self-hosted worker has none
//forge:root-only worker
func NewSecretExecResolver(d SecretExecResolverDeps) secretexec.Resolver {
	if d.Worker.GetHostedActionsUrl() == "" {
		return nil
	}
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	secret := ControlPlaneEndpoint(d.ControlPlane).InternalServiceSecret
	if secret == "" {
		log.Warn("run_with_secrets is DISABLED: internal service signer is missing")
		return nil
	}
	client, err := secretexec.New(secretexec.Deps{
		Store:  store.NewSecretExecTicketExtStore(d.DB.ORM()),
		Worker: d.Worker,
		Sign:   func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})
	if err != nil {
		log.Warn("run_with_secrets is DISABLED on this worker until the control-plane URL is accepted", "error", err)
		return nil
	}
	return client
}
