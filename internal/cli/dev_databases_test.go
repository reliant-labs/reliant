package cli

import (
	"strings"
	"testing"
)

// svcWithClusterDSN builds a cluster-bound workload whose env declares a
// DATABASE_URL — the shape a k8s workload uses.
func svcWithClusterDSN(name, dsn string) WorkloadEntity {
	return clusterWL(name, "k3d-dev", "dev", withEnv("DATABASE_URL", dsn))
}

// svcWithHostDSN builds a host-bound workload whose env declares a DSN.
func svcWithHostDSN(name, dsn string) WorkloadEntity {
	return hostWL(name, withEnv("DATABASE_URL", dsn))
}

// The regression this change exists for. An env with two DISTINCT databases
// got exactly one created, because resolveSeedDSN returns the first match
// and stops. The second surfaced only as a crash-looping pod:
//
//	FATAL: database "reliant_my_new_feature" does not exist (SQLSTATE 3D000)
func TestDevDatabaseDSNs_CollectsEveryDistinctDatabase(t *testing.T) {
	primary := "postgres://postgres:postgres@localhost:5434/control_plane_dev?sslmode=disable"
	entities := &KCLEntities{Workloads: []WorkloadEntity{
		svcWithHostDSN("admin-server", primary),
		svcWithClusterDSN("daemon-gateway",
			"postgres://postgres:postgres@host.k3d.internal:5434/reliant_my_new_feature?sslmode=disable"),
		svcWithClusterDSN("workspace-controller",
			"postgres://postgres:postgres@host.k3d.internal:5434/control_plane_wt?sslmode=disable"),
	}}

	got := devDatabaseDSNs(entities, primary)
	if len(got) != 3 {
		t.Fatalf("want 3 distinct databases, got %d: %v", len(got), got)
	}
	if got[0] != primary {
		t.Errorf("primary must come first, got %q", got[0])
	}
	for _, want := range []string{"reliant_my_new_feature", "control_plane_wt"} {
		found := false
		for _, dsn := range got {
			if strings.Contains(dsn, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("database %q was never collected: %v", want, got)
		}
	}
}

// A cluster DSN reaches the developer's machine via the docker host-gateway
// alias, which does NOT resolve on the host. Dialing it verbatim fails with
// "no such host", so it must be rewritten to loopback.
func TestDevDatabaseDSNs_RewritesHostGatewayAliasToLoopback(t *testing.T) {
	primary := "postgres://postgres:postgres@localhost:5434/app?sslmode=disable"
	entities := &KCLEntities{Workloads: []WorkloadEntity{
		svcWithClusterDSN("gw",
			"postgres://postgres:postgres@host.k3d.internal:5434/other?sslmode=disable"),
	}}

	got := devDatabaseDSNs(entities, primary)
	if len(got) != 2 {
		t.Fatalf("want 2 DSNs, got %v", got)
	}
	if strings.Contains(got[1], "host.k3d.internal") {
		t.Errorf("host-gateway alias must be rewritten for host-side dialing, got %q", got[1])
	}
	if !strings.Contains(got[1], "localhost:5434/other") {
		t.Errorf("want localhost:5434/other, got %q", got[1])
	}
}

// The same database reached under two spellings is ONE database. Creating it
// twice is harmless but the second CREATE is a needless round trip, and the
// dedup is what keeps the primary from being re-ensured under its alias.
func TestDevDatabaseDSNs_DeduplicatesBySeverAndName(t *testing.T) {
	primary := "postgres://postgres:postgres@localhost:5434/app?sslmode=disable"
	entities := &KCLEntities{Workloads: []WorkloadEntity{
		// Same server+name as the primary, via the alias and different creds.
		svcWithClusterDSN("a", "postgres://other:pw@host.k3d.internal:5434/app?sslmode=require"),
		svcWithHostDSN("b", primary),
	}}

	got := devDatabaseDSNs(entities, primary)
	if len(got) != 1 {
		t.Fatalf("the same database under two spellings must collapse to one, got %v", got)
	}
}

// A DSN forge has no route to is NOT forge's to create. Guessing a route is
// how CREATE DATABASE lands on someone else's server.
func TestDevDatabaseDSNs_SkipsUnreachableHosts(t *testing.T) {
	primary := "postgres://postgres:postgres@localhost:5434/app?sslmode=disable"
	entities := &KCLEntities{Workloads: []WorkloadEntity{
		svcWithClusterDSN("managed",
			"postgres://u:p@prod-db.abc123.us-east-1.rds.amazonaws.com:5432/prod?sslmode=require"),
		svcWithClusterDSN("in-cluster",
			"postgres://u:p@postgres.svc.cluster.local:5432/incluster?sslmode=disable"),
	}}

	got := devDatabaseDSNs(entities, primary)
	if len(got) != 1 {
		t.Fatalf("only the primary is reachable; got %v", got)
	}
}

// A single-database project must behave exactly as before.
func TestDevDatabaseDSNs_SingleDatabaseUnchanged(t *testing.T) {
	primary := "postgres://postgres:postgres@localhost:5432/app?sslmode=disable"
	entities := &KCLEntities{Workloads: []WorkloadEntity{svcWithHostDSN("api", primary)}}

	got := devDatabaseDSNs(entities, primary)
	if len(got) != 1 || got[0] != primary {
		t.Fatalf("want exactly the primary, got %v", got)
	}
}

func TestHostReachableDSN(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"loopback":           {"postgres://u:p@localhost:5434/d", "postgres://u:p@localhost:5434/d"},
		"127.0.0.1":          {"postgres://u:p@127.0.0.1:5434/d", "postgres://u:p@127.0.0.1:5434/d"},
		"k3d gateway":        {"postgres://u:p@host.k3d.internal:5434/d", "postgres://u:p@localhost:5434/d"},
		"docker gateway":     {"postgres://u:p@host.docker.internal:5434/d", "postgres://u:p@localhost:5434/d"},
		"cluster-internal":   {"postgres://u:p@postgres.svc.cluster.local:5432/d", ""},
		"managed cloud host": {"postgres://u:p@db.example.com:5432/d", ""},
		"garbage":            {"not-a-dsn", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := hostReachableDSN(tc.in); got != tc.want {
				t.Errorf("hostReachableDSN(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// An in-cluster workload that reads DATABASE_URL from a Secret the env renders
// itself, with the DSN inline, declares that database as surely as one with a
// literal env value. control-plane's e2e declares its two databases only this
// way, so `forge env up e2e` created neither and the migrate Job died on
// `database "control_plane_e2e" does not exist`.
func TestDevDatabaseDSNs_FollowsRenderedSecretLiteral(t *testing.T) {
	entities := &KCLEntities{
		Workloads: []WorkloadEntity{
			clusterWL("admin-server", "k3d-cp", "cp-e2e", withSecretRef("DATABASE_URL", "db-credentials", "database-url")),
			clusterWL("reliant-api", "k3d-cp", "cp-e2e", withSecretRef("DATABASE_URL", "reliant-db-credentials", "database-url")),
			clusterWL("vaulted", "k3d-cp", "cp-e2e", withSecretRef("DATABASE_URL", "from-store", "database-url")),
		},
		SecretProvider: &SecretProviderEntity{Type: "rendered", Secrets: []RenderedSecretEntity{
			{Name: "db-credentials", Keys: map[string]RenderedSecretKeyEntity{
				"database-url": {From: "literal", Value: "postgres://postgres:postgres@host.k3d.internal:5434/control_plane_e2e?sslmode=disable"},
			}},
			// A store-sourced key carries no value in the KCL output: not read.
			{Name: "from-store", Keys: map[string]RenderedSecretKeyEntity{
				"database-url": {From: "file", Key: "vaulted_dsn"},
			}},
		}},
		RenderedSecrets: []RenderedSecretEntity{
			{Name: "reliant-db-credentials", Cluster: "k3d-cp", Namespace: "cp-e2e", Keys: map[string]RenderedSecretKeyEntity{
				"database-url": {From: "literal", Value: "postgres://postgres:postgres@host.k3d.internal:5434/reliant_e2e?sslmode=disable"},
			}},
		},
	}

	got := devDatabaseDSNs(entities, "")
	want := []string{
		"postgres://postgres:postgres@localhost:5434/control_plane_e2e?sslmode=disable",
		"postgres://postgres:postgres@localhost:5434/reliant_e2e?sslmode=disable",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("devDatabaseDSNs = %v, want %v", got, want)
	}
}

func TestDeclaredDatabaseURLs_ScopesRenderedSecrets(t *testing.T) {
	secret := func(cluster, namespace, database string) RenderedSecretEntity {
		return RenderedSecretEntity{
			Name: "db-credentials", Cluster: cluster, Namespace: namespace,
			Keys: map[string]RenderedSecretKeyEntity{
				"database-url": {From: "literal", Value: "postgres://u:p@localhost:5434/" + database},
			},
		}
	}
	workload := func(name, cluster, namespace string) WorkloadEntity {
		return clusterWL(name, cluster, namespace, withSecretRef("DATABASE_URL", "db-credentials", "database-url"))
	}
	for _, provider := range []bool{false, true} {
		t.Run(map[bool]string{false: "bundle", true: "provider"}[provider], func(t *testing.T) {
			entries := []RenderedSecretEntity{
				secret("k3d-other", "other", "unrelated"),
				secret("k3d-a", "one", "first"),
				secret("k3d-a", "two", "second"),
				secret("k3d-b", "one", "third"),
				secret("k3d-a", "", "default"),
			}
			entities := &KCLEntities{
				ClusterTarget: &ClusterTargetEntity{Cluster: "k3d-a", Namespace: "default"},
				Workloads: []WorkloadEntity{
					workload("first", "k3d-a", "one"),
					workload("second", "k3d-a", "two"),
					workload("third", "k3d-b", "one"),
					workload("default", "k3d-a", ""),
					workload("external", "k3d-b", "two"),
					hostWL("host", withSecretRef("DATABASE_URL", "db-credentials", "database-url")),
				},
				RenderedSecrets: entries,
			}
			if provider {
				entities.RenderedSecrets = nil
				entities.SecretProvider = &SecretProviderEntity{Type: "rendered", Secrets: entries}
			}
			got := declaredDatabaseURLs(entities)
			want := []string{
				"postgres://u:p@localhost:5434/first",
				"postgres://u:p@localhost:5434/second",
				"postgres://u:p@localhost:5434/third",
				"postgres://u:p@localhost:5434/default",
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("declaredDatabaseURLs = %v, want %v", got, want)
			}
		})
	}
}

// With no primary (an e2e env), only the declared databases are returned:
// no empty entry for a primary that does not exist.
func TestDevDatabaseDSNs_NoPrimary(t *testing.T) {
	if got := devDatabaseDSNs(&KCLEntities{}, ""); len(got) != 0 {
		t.Fatalf("an env that declares no database ensures none, got %v", got)
	}
}
