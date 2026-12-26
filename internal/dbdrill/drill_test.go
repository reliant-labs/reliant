package dbdrill

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/reliant-labs/forge/pkg/pgtest"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// Set once for every test: they run in parallel.
func init() { pollInterval = time.Millisecond }

const testConfig = `{
  "schema": "forge.dbdrill.config/v1",
  "name": "orders",
  "namespace": "db-drill",
  "database": "orders",
  "owner": "orders",
  "source": {"destination_path": "gs://backups/orders", "server_name": "orders"},
  "cluster": {"image": "ghcr.io/cloudnative-pg/postgresql:16.4", "storage_gib": 20, "memory": "1Gi"},
  "target_age": "10m",
  "checks": {"rows": [{"table": "public.orders", "min": 1}]}
}`

func testDrillConfig(t *testing.T) Config {
	t.Helper()
	c, err := ParseConfig([]byte(testConfig))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// fakeCluster is the two APIs, with an operator that finishes every restore as
// soon as the Cluster is created, and records what was created.
func fakeCluster(t *testing.T, ready bool, objects ...runtime.Object) (*dynamicfake.FakeDynamicClient, map[string]*unstructured.Unstructured) {
	t.Helper()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{clusterGVR: "ClusterList", storeGVR: "ObjectStoreList"}, objects...)
	created := map[string]*unstructured.Unstructured{}
	dyn.PrependReactor("create", "*", func(a k8stesting.Action) (bool, runtime.Object, error) {
		u := a.(k8stesting.CreateAction).GetObject().(*unstructured.Unstructured)
		if ready && u.GetKind() == "Cluster" {
			u.Object["status"] = map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
		}
		created[u.GetKind()] = u.DeepCopy()
		return false, nil, nil
	})
	return dyn, created
}

func gone(t *testing.T, dyn *dynamicfake.FakeDynamicClient) {
	t.Helper()
	for _, gvr := range []schema.GroupVersionResource{clusterGVR, storeGVR} {
		l, err := dyn.Resource(gvr).Namespace("db-drill").List(context.Background(), metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(l.Items) != 0 {
			t.Errorf("%s left behind: %d", gvr.Resource, len(l.Items))
		}
	}
}

func TestDrill_RestoresChecksAndRemoves(t *testing.T) {
	t.Parallel()
	dyn, created := fakeCluster(t, true)
	kube := fake.NewClientset()
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	d := &Drill{
		Config: testDrillConfig(t), Dynamic: dyn, Kube: kube,
		Now: func() time.Time { return start },
		Inspect: func(_ context.Context, password string, reference time.Time, r *Report) error {
			if len(password) < 32 || !reference.Equal(start.Add(-10*time.Minute)) {
				t.Errorf("password length %d, reference %s", len(password), reference)
			}
			r.Checks = []CheckResult{{Check: "rows public.orders", OK: true}}
			return nil
		},
	}
	r := d.Run(context.Background())
	if !r.Success {
		t.Fatalf("report: %+v", r)
	}

	cluster := created["Cluster"]
	spec, err := json.Marshal(cluster.Object["spec"])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"recoveryTarget":{"targetTime":"2026-01-02T02:54:05Z"}`,
		`"barmanObjectName":"orders-drill","serverName":"orders"`,
		`"instances":1`,
	} {
		if !strings.Contains(string(spec), want) {
			t.Errorf("cluster lacks %s:\n%s", want, spec)
		}
	}
	// It must never write to the store it restores from.
	for _, forbidden := range []string{"isWALArchiver", `"plugins"`, `"backup"`} {
		if strings.Contains(string(spec), forbidden) {
			t.Errorf("the drill's cluster declares %s:\n%s", forbidden, spec)
		}
	}
	if got := cluster.GetLabels()[Label]; got != "orders" {
		t.Errorf("label = %q", got)
	}

	gone(t, dyn)
	// The password Secret is created and deleted, never read.
	for _, a := range kube.Actions() {
		if a.GetResource().Resource == "secrets" && a.GetVerb() != "create" && a.GetVerb() != "delete" {
			t.Errorf("the drill did %s on a Secret", a.GetVerb())
		}
	}
}

func TestDrill_FailedChecksStillRemove(t *testing.T) {
	t.Parallel()
	dyn, _ := fakeCluster(t, true)
	d := &Drill{
		Config: testDrillConfig(t), Dynamic: dyn, Kube: fake.NewClientset(),
		Inspect: func(context.Context, string, time.Time, *Report) error { return errors.New("1 of 1 checks failed") },
	}
	r := d.Run(context.Background())
	if r.Success || r.Error != "1 of 1 checks failed" || r.CleanupError != "" {
		t.Fatalf("report: %+v", r)
	}
	gone(t, dyn)
}

func TestDrill_ARestoreThatNeverFinishesFailsAndIsRemoved(t *testing.T) {
	t.Parallel()
	dyn, _ := fakeCluster(t, false)
	cfg := testDrillConfig(t)
	cfg.timeout = 20 * time.Millisecond
	r := (&Drill{Config: cfg, Dynamic: dyn, Kube: fake.NewClientset()}).Run(context.Background())
	if r.Success || !strings.Contains(r.Error, "did not finish") || r.CleanupError != "" {
		t.Fatalf("report: %+v", r)
	}
	gone(t, dyn)
}

// A Cluster of the drill's name that the drill did not create is somebody's
// database. It is refused and left alone.
func TestDrill_RefusesAClusterItDidNotCreate(t *testing.T) {
	t.Parallel()
	theirs := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "postgresql.cnpg.io/v1", "kind": "Cluster"}}
	theirs.SetName("orders-drill")
	theirs.SetNamespace("db-drill")
	dyn, created := fakeCluster(t, true, theirs)
	r := (&Drill{Config: testDrillConfig(t), Dynamic: dyn, Kube: fake.NewClientset()}).Run(context.Background())
	if r.Success || !strings.Contains(r.Error, "deletes only what it created") {
		t.Fatalf("report: %+v", r)
	}
	if len(created) != 0 {
		t.Errorf("created %v", created)
	}
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "delete" {
			t.Errorf("deleted %v", a)
		}
	}
}

func TestParseConfig_Refuses(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ old, new, want string }{
		"unknown field": {`"target_age"`, `"targetAge"`, "unknown field"},
		"no proof":      {`"min": 1`, `"min": 0`, "an empty database passes"},
		"no image":      {`"image": "ghcr.io/cloudnative-pg/postgresql:16.4", `, ``, "cluster.image is required"},
		"local path":    {`gs://backups/orders`, `/var/backups`, "gs:// or s3://"},
		"bad duration":  {`"10m"`, `"soon"`, "positive duration"},
		"bad table":     {`public.orders`, `a.b.c`, "table or schema.table"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseConfig([]byte(strings.Replace(testConfig, tc.old, tc.new, 1)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestVerify(t *testing.T) {
	testkit.Slow(t, "queries a real postgres")
	dsn, cleanup, err := pgtest.NewURL()
	if err != nil {
		t.Fatalf("pgtest.NewURL: %v", err)
	}
	t.Cleanup(cleanup)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, q := range []string{
		`CREATE TABLE schema_migrations (version bigint NOT NULL, dirty boolean NOT NULL)`,
		`INSERT INTO schema_migrations VALUES (42, false)`,
		`CREATE TABLE "Orders" (created_at timestamptz NOT NULL)`,
		`INSERT INTO "Orders" VALUES ('2026-01-02T03:00:00Z'), ('2026-01-01T00:00:00Z')`,
		`CREATE TABLE empty (created_at timestamptz)`,
	} {
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	reference := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)

	r := Report{}
	err = verify(ctx, conn, Checks{
		SchemaMigrations: &MigrationCheck{Table: "schema_migrations", MinVersion: 42},
		Rows:             []RowCheck{{Table: "public.Orders", Min: 2}},
		Freshness:        []FreshnessCheck{{Table: "Orders", Column: "created_at", maxAge: 2 * time.Hour}},
	}, reference, &r)
	if err != nil {
		t.Fatalf("%v: %+v", err, r.Checks)
	}
	if r.SchemaVersion == nil || *r.SchemaVersion != 42 {
		t.Errorf("schema version = %v", r.SchemaVersion)
	}
	if want := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC); r.RecoveredTo == nil || !r.RecoveredTo.Equal(want) {
		t.Errorf("recovered to %v, want %s", r.RecoveredTo, want)
	}

	// Every failing check is reported, a missing table among them.
	r = Report{}
	err = verify(ctx, conn, Checks{
		SchemaMigrations: &MigrationCheck{Table: "schema_migrations", MinVersion: 43},
		Rows:             []RowCheck{{Table: "nope", Min: 1}, {Table: "Orders", Min: 3}},
		Freshness: []FreshnessCheck{
			{Table: "Orders", Column: "created_at", maxAge: time.Minute},
			{Table: "empty", Column: "created_at", maxAge: time.Hour},
		},
	}, reference, &r)
	if err == nil || err.Error() != "5 of 5 checks failed" {
		t.Fatalf("got %v: %+v", err, r.Checks)
	}
}
