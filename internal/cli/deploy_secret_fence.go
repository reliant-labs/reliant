package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/internal/cluster"
)

// fenceSecretReads marks ctx for an env with secret_checks = "declared": no
// kubectl or client-go call under it may read or patch a Secret.
func fenceSecretReads(ctx context.Context, e *KCLEntities) context.Context {
	if !declaredSecretChecks(e) {
		return ctx
	}
	return cluster.WithSecretReadsFenced(ctx, `secret_checks = "declared"`)
}

// refuseSecretReadingSteps refuses, before anything is written, the deploy
// steps that cannot run without reading a Secret, naming what to declare
// instead. Nil unless ctx is fenced.
func refuseSecretReadingSteps(ctx context.Context, env string, e *KCLEntities) error {
	reason, fenced := cluster.SecretReadsFenced(ctx)
	if !fenced {
		return nil
	}
	var names []string
	for _, k := range deployMintedKubeconfigSecrets(e) {
		names = append(names, k.Name)
	}
	if len(names) == 0 {
		return nil
	}
	return fmt.Errorf("%w (%s): env %q mints the kubeconfig Secret(s) %s, which reads a ServiceAccount token Secret.\n"+
		"  Keep each kubeconfig in a secret store and declare a forge.ExternalSecret with a source for it,\n"+
		"  or deploy this env with secret_checks = \"live\" as an identity that may read Secrets.\n"+
		"  Nothing was applied", cluster.ErrSecretReadFenced, reason, env, strings.Join(names, ", "))
}

// mintUpKubeconfigSecrets is `env up`'s mint, under the env's secret_checks:
// it runs ahead of the deploy, so the deploy's own refusal would come too late.
func mintUpKubeconfigSecrets(ctx context.Context, env string, e *KCLEntities, ownerNetwork, namespace string) error {
	ctx = fenceSecretReads(ctx, e)
	if err := refuseSecretReadingSteps(ctx, env, e); err != nil {
		return err
	}
	return mintKubeconfigSecrets(ctx, e.KubeconfigSecrets, ownerNetwork, namespace)
}
