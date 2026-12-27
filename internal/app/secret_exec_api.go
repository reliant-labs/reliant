package app

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/gen/controlplane/services/secret_store/v1/controlplanev1connect"
	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/handlers/secret_exec"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/secretlisting"
	"github.com/reliant-labs/reliant/internal/store"
)

// The API server's half of `reliant secret exec` (internal/handlers/secret_exec):
// the secrets a caller may use, asked of the control plane with the caller's
// own bearer, and the resolver that mints an approved card's ticket and
// resolves it through the private controller, as the worker's
// run_with_secrets does. Both are nil (the command is refused) without a
// hosted control plane, and the resolver also without
// RELIANT_API_HOSTED_ACTIONS_URL.

// secretExecCatalogFactory asks ListUsableSecrets with one bearer per request.
type secretExecCatalogFactory struct {
	cp     *configv1.ControlPlaneConfig
	client secretlisting.Client
}

// ForBearer implements secret_exec.Catalogs.
func (f secretExecCatalogFactory) ForBearer(bearer string) tools.SecretUseCatalog {
	return tools.ListerCatalog{Lister: secretlisting.New(secretlisting.Deps{
		ControlPlane: f.cp,
		Client:       f.client,
		Session:      func(context.Context, string) (string, bool) { return bearer, bearer != "" },
	})}
}

// secretExecCatalogs is nil when self-hosted: hosted secrets live in the
// control plane.
func secretExecCatalogs(cp *configv1.ControlPlaneConfig) secret_exec.Catalogs {
	if !ControlPlaneEndpoint(cp).Hosted() {
		return nil
	}
	base := strings.TrimRight(controlplane.EndpointFrom(cp).URL, "/")
	client := controlplanev1connect.NewSecretStoreServiceClient(observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 60 * time.Second}), base)
	return secretExecCatalogFactory{cp: cp, client: client}
}

// apiSecretExecResolver is NewSecretExecResolver for the API server: the same
// uninstrumented client over the private controller, configured by the API
// server's own hosted_actions_url. A bad configuration degrades the command,
// never startup.
func apiSecretExecResolver(repo orm.Context, cp *configv1.ControlPlaneConfig, api *configv1.ApiServerConfig, log *slog.Logger) secretexec.Resolver {
	if api.GetHostedActionsUrl() == "" {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	secret := ControlPlaneEndpoint(cp).InternalServiceSecret
	if secret == "" {
		log.Warn("reliant secret exec is DISABLED: internal service signer is missing")
		return nil
	}
	client, err := secretexec.New(secretexec.Deps{
		Store: store.NewSecretExecTicketExtStore(repo),
		// secretexec reads the private hop from a WorkerConfig; the API
		// server's own fields name the same controller.
		Worker: &configv1.WorkerConfig{HostedActionsUrl: api.GetHostedActionsUrl(), HostedActionsCaFile: api.GetHostedActionsCaFile()},
		Sign:   func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})
	if err != nil {
		log.Warn("reliant secret exec is DISABLED until the control-plane URL is accepted", "error", err)
		return nil
	}
	return client
}
