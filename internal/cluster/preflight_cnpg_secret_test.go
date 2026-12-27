package cluster

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"testing"
)

// cnpgStream is what an env with two forge.ManagedDatabases renders, beside
// the Deployment reading them: one Cluster CloudNativePG generates the
// application login for, and one that was handed its login, so nothing in the
// release writes the "-app" Secret of the second.
const cnpgStream = `apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: store
  namespace: shop
spec:
  bootstrap:
    initdb:
      database: store
      owner: store_app
---
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: handed
  namespace: shop
spec:
  bootstrap:
    initdb:
      secret:
        name: handed-login
---
apiVersion: example.com/v1
kind: Cluster
metadata:
  name: lookalike
  namespace: shop
spec:
  superuserSecret: {name: not-a-cnpg-superuser}
  certificates:
    serverCASecret: not-a-cnpg-ca
    serverTLSSecret: not-a-cnpg-server
    clientCASecret: not-a-cnpg-client-ca
    replicationTLSSecret: not-a-cnpg-replication
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: shop
spec:
  template:
    spec:
      containers:
        - name: api
          env:
            - name: DATABASE_URL
              valueFrom: {secretKeyRef: {name: store-app, key: uri}}
            - name: HANDED_URL
              valueFrom: {secretKeyRef: {name: handed-app, key: uri}}
            - name: LOOKALIKE_URL
              valueFrom: {secretKeyRef: {name: lookalike-app, key: uri}}
            - name: SUPERUSER_URL
              valueFrom: {secretKeyRef: {name: store-superuser, key: uri}}
      volumes:
        - name: ca
          secret: {secretName: store-ca}
`

// A first deploy with a ManagedDatabase was refused with "Secret shop/store-app
// missing keys: [(the Secret does not exist)]": CloudNativePG writes that
// Secret when it reconciles the Cluster this very apply creates.
func TestPreflight_CloudNativePGSecretsAreProvidedByTheRelease(t *testing.T) {
	const hub = "gke_prod"
	secrets, _ := newPlacedSecretGetter(map[string]map[string]map[string]struct{}{hub: {}})
	res, _ := PreflightReport(context.Background(), PreflightOpts{
		Manifests: cnpgStream, Context: hub, Namespace: "shop", Secrets: secrets,
	})
	var missing []string
	for name := range res.MissingSecretKeys {
		missing = append(missing, name)
	}
	sort.Strings(missing)
	// store-superuser is not generated: the Cluster does not enable superuser
	// access. handed-app and lookalike-app have no writer in the release, and
	// handed-login is what the second Cluster must be given.
	want := []string{"shop/handed-app", "shop/handed-login", "shop/lookalike-app", "shop/store-superuser"}
	if !slices.Equal(missing, want) {
		t.Errorf("missing Secrets = %v, want %v", missing, want)
	}
}

// Supplied CNPG credentials and every certificate reference must remain demand
// even when the same Cluster supplies the application's generated login.
func TestPreflight_CloudNativePGSuppliedSecretsAreRequired(t *testing.T) {
	for _, field := range []string{"superuserSecret", "serverCASecret", "serverTLSSecret", "clientCASecret", "replicationTLSSecret"} {
		t.Run(field, func(t *testing.T) {
			spec := "  enableSuperuserAccess: true\n  superuserSecret: {name: custom-secret}\n"
			if field != "superuserSecret" {
				spec = fmt.Sprintf("  certificates:\n    %s: custom-secret\n", field)
			}
			stream := fmt.Sprintf(`apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: store
  namespace: database
spec:
%s---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: database
spec:
  template:
    spec:
      containers:
        - name: api
          envFrom:
            - secretRef: {name: store-app}
`, spec)
			const hub = "gke_prod"
			secrets, asked := newPlacedSecretGetter(map[string]map[string]map[string]struct{}{
				hub:     {"shop/custom-secret": {}},
				"other": {"database/custom-secret": {}},
			})
			res, _ := PreflightReport(context.Background(), PreflightOpts{
				Manifests: stream, Context: hub, Namespace: "shop", Secrets: secrets,
			})
			if len(res.MissingSecretKeys) != 1 || len(res.MissingSecretKeys["database/custom-secret"]) == 0 {
				t.Errorf("missing Secrets = %v, want only database/custom-secret", res.MissingSecretKeys)
			}
			if got := asked(); !slices.Equal(got, []string{hub + ":database/custom-secret"}) {
				t.Errorf("lookups = %v, want the Cluster's namespace and context only", got)
			}
			misses := CheckSecretSupply(stream, nil)
			if len(misses) != 1 || misses[0].Secret != "custom-secret" || !slices.Equal(misses[0].Workloads, []string{"store"}) {
				t.Errorf("undeclared Secrets = %v, want custom-secret attributed to store", misses)
			}
			if misses := CheckSecretSupply(stream, []SecretSupply{{Name: "custom-secret"}}); len(misses) != 0 {
				t.Errorf("supplied Secret still demanded: %v", misses)
			}
			secrets, _ = newPlacedSecretGetter(map[string]map[string]map[string]struct{}{
				hub: {"database/custom-secret": {}},
			})
			res, _ = PreflightReport(context.Background(), PreflightOpts{
				Manifests: stream, Context: hub, Namespace: "shop", Secrets: secrets,
			})
			if len(res.MissingSecretKeys) != 0 {
				t.Errorf("existing Secret still demanded: %v", res.MissingSecretKeys)
			}
		})
	}
}

// The gate with no cluster to ask (a local cluster, --dry-run) reads supply by
// name, and must know the same writer.
func TestCheckSecretSupply_CloudNativePGClusterSupplies(t *testing.T) {
	var undeclared []string
	for _, miss := range CheckSecretSupply(cnpgStream, nil) {
		undeclared = append(undeclared, miss.Secret)
	}
	sort.Strings(undeclared)
	want := []string{"handed-app", "handed-login", "lookalike-app", "store-superuser"}
	if !slices.Equal(undeclared, want) {
		t.Errorf("undeclared Secrets = %v, want %v", undeclared, want)
	}
}
