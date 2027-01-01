package serverkit

// adminenv.go — the admin listener's one contact with the environment.
//
// The FORGE_ADMIN_* variables (and FORGE_RELEASE, HOSTNAME) are a contract
// between the platform and forge's own admin listener, not app
// configuration: forge's render sets them on a workload of an env that
// enables admin actions (forge.AdminActions), the control plane delivers the
// values behind them, and no project config declares or sets them. Like
// observe/otelenv.go's OTEL_* variables, no typed config object can carry
// them, so this file — and only this file — reads them (pkg/.golangci.yml).

import (
	"os"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/pkg/auth"
)

// AdminConfigFromEnv reads the admin listener's block from the process
// environment (the Env* names, FORGE_RELEASE and HOSTNAME).
func AdminConfigFromEnv() AdminConfig {
	return AdminConfig{
		Addr:          strings.TrimSpace(os.Getenv(EnvAdminAddr)),
		Disabled:      envTrue(EnvAdminActionsDisabled),
		Keys:          auth.JWKSSnapshot{File: os.Getenv(EnvAdminJWKSFile), Inline: os.Getenv(EnvAdminJWKS)},
		Issuer:        strings.TrimSpace(os.Getenv(EnvAdminIssuer)),
		IssuerFile:    os.Getenv(EnvAdminIssuerFile),
		Audience:      strings.TrimSpace(os.Getenv(EnvAdminAudience)),
		AudienceFile:  os.Getenv(EnvAdminAudienceFile),
		Impersonation: envTrue(EnvAdminImpersonation),
		Release:       os.Getenv(envRelease),
		Instance:      os.Getenv(envInstance),
	}
}

func envTrue(name string) bool {
	v, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(name)))
	return err == nil && v
}
