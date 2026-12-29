package deploy

import (
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// DatabasePoolerName is the CloudNativePG Pooler a ManagedDatabase that
// declares spec.pooler renders: "<database>-pooler-rw". CNPG names the
// Pooler's Deployment, Service and ServiceAccount after it, so it is also the
// host a pooled client dials (port 5432) in the database's namespace.
func DatabasePoolerName(databaseName string) string { return databaseName + "-pooler-rw" }

// DatabasePoolerCredentialSecretName is the Secret a pooled DatabaseRef reads:
// "<database>-pooler-app". CNPG publishes no pooler credential, so this name
// IS forge's choice: the same keys as DatabaseCredentialSecretName's
// "<database>-app" (same role, password and database), with host, uri and
// jdbc-uri aimed at DatabasePoolerName. The hosted platform composes it from
// "<database>-app" and recomposes it when that password rotates. forge does
// not compose it on a cluster you run, which is why a cluster deploy refuses
// a pooled reference.
func DatabasePoolerCredentialSecretName(databaseName string) string {
	return databaseName + "-pooler-app"
}

// The PgBouncer parameters every rendered Pooler carries. They are fixed, not
// spec fields: the spec states a mode and a size, and these are what make
// either of them safe.
//
//   - max_client_conn 500: client connections one PgBouncer pod accepts. It
//     costs a few KiB each, so it can sit far above what the database
//     itself accepts; that gap is the point of a pooler.
//   - default_pool_size 20: server connections per (user, database) pair,
//     per pod. At the 3-instance maximum that is 60 server connections,
//     inside Postgres's default max_connections of 100 with the instances'
//     own and the read-only roles' sessions beside it.
//   - max_prepared_statements 200: PgBouncer (>= 1.21) tracks
//     protocol-level prepared statements in transaction mode, so drivers
//     that prepare (pgx, JDBC, asyncpg) work behind it without
//     statement_cache workarounds. 0, PgBouncer's default, breaks them.
var databasePoolerParameters = map[string]any{
	"max_client_conn":         "500",
	"default_pool_size":       "20",
	"max_prepared_statements": "200",
}

// The resources of each PgBouncer pod: explicit, so a namespace LimitRange
// default (hosting's is far larger) never sizes it, and the platform can
// price a pooler from its declaration alone. The memory limit equals the
// request: PgBouncer and CNPG's instance manager beside it need a few tens of
// MiB, and a pod that cannot exceed its request is never the one evicted
// under node memory pressure. CPU may burst to the limit: PgBouncer is one
// thread and latency-bound, and throttling it at its request would add
// latency to every query.
const (
	DatabasePoolerCPURequest    = "100m"
	DatabasePoolerCPULimit      = "500m"
	DatabasePoolerMemoryRequest = "128Mi"
	DatabasePoolerMemoryLimit   = "128Mi"
)

// cnpgPoolerContainer is the container CNPG runs PgBouncer in. A template
// container of this name is merged into it, so only what forge decides is
// written and CNPG keeps the image and command.
const cnpgPoolerContainer = "pgbouncer"

// renderDatabasePooler renders the CloudNativePG Pooler of a ManagedDatabase
// whose spec declares one (spec already defaulted): type rw, in front of the
// Cluster of the same name, in the Cluster's namespace.
//
// THE POD TEMPLATE IS WRITTEN, NOT LEFT TO CNPG. Like enableSuperuserAccess,
// what makes the pod safe is stated rather than inherited from an operator
// default that a CNPG release may change: non-root, no privilege escalation,
// a read-only root filesystem, every capability dropped and the runtime's
// seccomp profile, which is the restricted Pod Security Standard a hosted
// namespace enforces. Resources are explicit for the reason the constants
// give. The template also carries forge's part-of label and the env stamp;
// CNPG adds its own (cnpg.io/cluster, cnpg.io/podRole=pooler,
// cnpg.io/poolerName, app.kubernetes.io/component=pooler), which is what a
// NetworkPolicy keys a pooler's own allows on, apart from the instances'.
//
// A platform placement (ctx.DatabasePlacement) pins the pooler where the
// instances may run, by node selector and tolerations. Zone spread is not
// applied: it concerns where data lives, and a pooler holds none.
func renderDatabasePooler(name string, p v1alpha1.DatabasePooler, ctx Context) *unstructured.Unstructured {
	poolerName := DatabasePoolerName(name)
	labels := map[string]any{}
	for k, v := range managedLabels(poolerName, ctx.PartOf) {
		labels[k] = v
	}
	// The pod template carries only the labels CNPG keeps: it writes its
	// own app.kubernetes.io/name and managed-by over a template's (verified
	// on CNPG 1.30), so forge's would be dead letters there.
	podLabels := map[string]any{LabelPartOf: labels[LabelPartOf]}
	if ctx.Env != "" {
		podLabels[LabelEnv] = ctx.Env
	}

	params := map[string]any{}
	for k, v := range databasePoolerParameters {
		params[k] = v
	}
	podSpec := map[string]any{
		"securityContext": map[string]any{
			"runAsNonRoot":   true,
			"seccompProfile": map[string]any{"type": "RuntimeDefault"},
		},
		"containers": []any{map[string]any{
			"name": cnpgPoolerContainer,
			"resources": map[string]any{
				"requests": map[string]any{"cpu": DatabasePoolerCPURequest, "memory": DatabasePoolerMemoryRequest},
				"limits":   map[string]any{"cpu": DatabasePoolerCPULimit, "memory": DatabasePoolerMemoryLimit},
			},
			"securityContext": map[string]any{
				"runAsNonRoot":             true,
				"allowPrivilegeEscalation": false,
				"readOnlyRootFilesystem":   true,
				"capabilities":             map[string]any{"drop": []any{"ALL"}},
				"seccompProfile":           map[string]any{"type": "RuntimeDefault"},
			},
		}},
	}
	if pl := ctx.DatabasePlacement; pl != nil {
		if len(pl.NodeSelector) > 0 {
			sel := map[string]any{}
			for k, v := range pl.NodeSelector {
				sel[k] = v
			}
			podSpec["nodeSelector"] = sel
		}
		if tols := databaseTolerations(pl.Tolerations); len(tols) > 0 {
			podSpec["tolerations"] = tols
		}
	}

	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "postgresql.cnpg.io/v1",
		"kind":       "Pooler",
		"metadata": map[string]any{
			"name":      poolerName,
			"namespace": ctx.Namespace,
			"labels":    labels,
		},
		"spec": map[string]any{
			"cluster":   map[string]any{"name": name},
			"type":      "rw",
			"instances": int64(p.Instances),
			"pgbouncer": map[string]any{
				"poolMode":   string(p.Mode),
				"parameters": params,
			},
			"template": map[string]any{
				"metadata": map[string]any{"labels": podLabels},
				"spec":     podSpec,
			},
		},
	}}
}

// CheckDatabasePoolerNames refuses names in one namespace that collide with
// what a ManagedDatabase's Pooler creates. pooled lists the databases that
// declare a pooler; workloads and databases are every Workload and
// ManagedDatabase in the namespace.
//
//   - A Workload named DatabasePoolerName(db) would share the Pooler's
//     Deployment, Service and ServiceAccount: one apply overwrites the
//     other, and the workload's pods would run as the pooler's identity.
//   - A ManagedDatabase named DatabasePoolerName(db) has a Cluster whose
//     ServiceAccount (CNPG names it after the Cluster) is the Pooler's.
//   - A ManagedDatabase named "<db>-pooler" publishes its own credential as
//     "<db>-pooler-app", which is DatabasePoolerCredentialSecretName(db): a
//     pooled reference to db would read the other database's password.
//
// The check is by name; each list's own duplicates are its renderer's
// business.
func CheckDatabasePoolerNames(workloads, databases, pooled []string) error {
	workload := map[string]bool{}
	for _, w := range workloads {
		workload[w] = true
	}
	database := map[string]bool{}
	for _, d := range databases {
		database[d] = true
	}
	var clashes []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			clashes = append(clashes, s)
		}
	}
	for _, db := range pooled {
		pooler := DatabasePoolerName(db)
		if workload[pooler] {
			add(fmt.Sprintf("workload %q is the name of database %q's pooler (its Deployment, Service and ServiceAccount)", pooler, db))
		}
		if database[pooler] {
			add(fmt.Sprintf("database %q is the name of database %q's pooler (their pods would share a ServiceAccount)", pooler, db))
		}
		if other := strings.TrimSuffix(DatabasePoolerCredentialSecretName(db), "-app"); database[other] {
			add(fmt.Sprintf("database %q publishes its credential as %q, the Secret a pooled reference to database %q reads", other, DatabaseCredentialSecretName(other), db))
		}
	}
	if len(clashes) == 0 {
		return nil
	}
	sort.Strings(clashes)
	return fmt.Errorf("a ManagedDatabase's pooler collides with another name in its namespace: %s. Rename one of them, or drop the pooler",
		strings.Join(clashes, "; "))
}
