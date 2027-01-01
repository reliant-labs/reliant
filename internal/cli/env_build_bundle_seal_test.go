package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/mlremediate"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/telemetry"
)

// bundleSealExclusions are the release.Shape fields the bundle deliberately
// does NOT take from the declaration: bundle.Build projects them itself from
// the manifest stream it packages, so a caller cannot pass them.
var bundleSealExclusions = map[string]string{
	"Objects": "projected by bundle.Build from the manifests it packages, never passed in",
}

// fullyDeclaredShape sets every release.Shape field a declaration can carry to
// a non-default value. TestBundleSealsEveryShapeField fails when a field is
// added to release.Shape and left zero here, so a new field cannot be added
// without deciding whether the bundle seals it.
func fullyDeclaredShape() release.Shape {
	replicas := 2
	policy := release.DefaultDeliveryPolicy()
	policy.VulnGate.Mode = release.DeliveryEnforce
	delivery := release.ShapeIdentityDelivery{
		Kind: release.ControlPlaneSecretIdentity, Name: "forge-identity-identity", Namespace: "app",
		Cluster: "prod-ctx", ConnectedCluster: "prod",
	}
	identity := release.ShapeIdentity{
		Name: "identity", Runtime: release.IdentityRuntimeHosted,
		Login: release.ShapeIdentityLogin{Mode: release.IdentityLoginNative},
		Roles: []release.ShapeIdentityRole{{Key: "admin", MembersFrom: release.IdentityMembersConsole}},
		Applications: []release.ShapeIdentityApplication{
			{Name: "prod:api", Workload: "api", Kind: release.IdentityAppNativeBroker},
		},
		Consumers:  []release.ShapeIdentityConsumer{{Workload: "api", Application: "prod:api"}},
		Deliveries: []release.ShapeIdentityDelivery{delivery},
	}
	return release.Shape{
		Kind:      release.EnvPersistent,
		Workloads: []release.ShapeWorkload{{Name: "api", Runtime: "cluster", Cluster: "prod-ctx", Artifact: "api", Replicas: &replicas, Unit: "reliant"}},
		Secrets:   []release.ShapeSecret{{Name: "DATABASE_URL", Provider: "external", DeclaredBy: []string{"api"}}},
		Domains:   []string{"api.acme.test"},
		Clusters:  []string{"prod-ctx"},

		ControlPlaneSecrets: []release.ShapeControlPlaneSecret{{
			Name: "telemetry", Namespace: "app", Cluster: "prod-ctx", ConnectedCluster: "prod",
			Kind: release.ControlPlaneSecretTelemetryToken, Keys: []string{"token"},
		}, {
			Name: delivery.Name, Namespace: delivery.Namespace, Cluster: delivery.Cluster, ConnectedCluster: delivery.ConnectedCluster,
			Kind: release.ControlPlaneSecretIdentity, Keys: []string{"ISSUER", "AUDIENCE"}, Required: true,
		}},
		Alerts: []release.ShapeAlert{{
			Alert: "HighErrorRate", Expr: "up == 0", For: "5m",
			Labels: map[string]string{"severity": "critical"}, Source: release.AlertSourceUser,
		}},
		AlertRoutes: []release.ShapeAlertRoute{
			{Match: map[string]string{"severity": "critical"}, Receiver: "pager"},
			{Receiver: "default"},
		},
		ObservabilityPolicy: &release.ShapeObservabilityPolicy{
			Enabled: true, Disabled: []string{release.ObsCategoryLogs}, OptIn: []string{release.ObsOptInReplay},
			Retention: &release.ShapeRetention{ReplayDays: 7, ErrorsDays: 60, ProductEventsDays: 120},
		},
		FrontendTelemetry: []release.ShapeFrontendTelemetry{{
			Frontend: "web", Sourcemaps: release.SourcemapsOff, ErrorsIgnore: []string{"AbortError", "re:^Failed"},
			Funnels: []release.ShapeFunnel{{ID: "onboarding", Title: "Onboarding", Steps: []string{"signup", "first_chat"}, Window: "7d", By: "user"}},
		}},
		DeliveryPolicy: &policy,
		DataAccess:     &release.ShapeDataAccess{DBQuery: release.DBQueryDeny, Storage: release.StorageAudited},
		Databases: []release.ShapeDatabase{{Name: "app-db", Dashboards: &release.ShapeDatabaseDashboards{
			Enabled: true, RowCap: 500, TimeoutMs: 3000, MaxConcurrency: 1,
		}}},
		ExternalDatabases: []release.ShapeExternalDatabase{{
			Name: "ledger", Cluster: "prod-ctx", Namespace: "app", Service: "pgbouncer", Database: "ledger_prod",
			Username: "ledger_ro", PasswordSecret: "ledger-ro", PasswordKey: "password", SSLMode: release.ExternalDatabaseSSLRequire,
			Reach: release.ExternalDatabaseReachDirect, Port: 6432,
		}},
		UptimeChecks: []release.ShapeUptimeCheck{{Name: "web", Target: "web", Method: "GET", IntervalSeconds: 60, TimeoutSeconds: 10, Source: release.UptimeSourceDefault}},
		StatusPage: &release.ShapeStatusPage{
			Title: "Shop status", Links: []release.ShapeStatusLink{{Label: "Help", URL: "https://shop.example.com/help"}},
			Components: []release.ShapeStatusComponent{{Name: "Website", Checks: []string{"web"}}},
		},
		ReleaseProbes: []release.ShapeReleaseProbe{{
			Target: "web", Kind: release.ReleaseProbeKindFrontend, Paths: []string{"/"}, Method: "GET",
			RatePerMin: 4, TimeoutSeconds: 10, Source: release.ReleaseProbeSourceDefault,
		}},
		ReleaseHealth: &release.ShapeReleaseHealth{
			WindowSeconds: 1800, MinRequests: 100, MaxErrorRateIncrease: 0.02, MaxP95Ratio: 2,
			NewIssueMinEvents: 5, FailOn: []string{release.HealthErrorRate, release.HealthLatency},
			Quiet: release.QuietHealthChecks,
		},
		Identity: &identity,
		// The same identity in both keys: the one form in which a shape may
		// carry both (release.Shape.validateIdentities), so this one shape
		// can set every field.
		Identities: []release.ShapeIdentity{identity},
		StoreSecrets: []release.ShapeStoreSecret{{
			Cluster: "prod-ctx", ConnectedCluster: "prod", Namespace: "app", Store: release.StoreOpenBao,
			Names: []string{"SIGNING_KEY", "SIGNING_PUB"}, Pins: []release.ShapeStorePin{{Name: "SIGNING_KEY", Version: 2}},
			Immutable: []string{"SIGNING_PUB"},
		}},
		GeneratedSecrets: []release.ShapeGeneratedSecret{{Store: release.StoreOpenBao, Kind: "rsa_2048", Names: []string{"SIGNING_KEY", "SIGNING_PUB"}}},
		OpenBao:          &release.ShapeOpenBao{Name: "openbao", Namespace: "openbao", Cluster: "prod-ctx", ConnectedCluster: "prod", Image: "quay.io/openbao/openbao:2.6.2"},
		ExternalSecretsOperators: []release.ShapeExternalSecretsOperator{
			{Cluster: "prod-ctx", ConnectedCluster: "prod", Namespace: "external-secrets", Version: "2.13.0"},
		},
		Applier: release.ApplierForge,
		Units: []release.ShapeUnit{
			{Name: "base", Applier: release.UnitApplierForge},
			{Name: "reliant", Applier: release.UnitApplierHub},
		},
		HostInfra: true,
		Buckets: []release.ShapeBucket{
			{Name: "media", RuntimeKind: release.BucketRuntimeS3, Bucket: "acme-prod-media", Endpoint: "https://acct.r2.cloudflarestorage.com"},
			{Name: "uploads", RuntimeKind: release.BucketRuntimeHosted, PublicRead: true},
		},
		Slos:            []release.ShapeSlo{{Workload: "api", Name: "availability", Service: "api", Kind: release.SloKindAvailability, Target: 0.999, WindowDays: 28, MinRequests: 100}},
		Preview:         &release.ShapePreview{Of: "preview", ExpiresAt: "2026-11-15T12:00:00Z", Source: "pr-12"},
		HostedFrontends: []release.ShapeHostedFrontend{{Frontend: "web", ReleaseURLs: new(bool)}},
		AdminActions: &release.ShapeAdminActions{
			Enabled: true, Port: release.DefaultAdminPort, RatePerMinute: 10, BulkMaxRows: 50, KeyGeneration: 2,
			Roles:          map[string]release.ShapeAdminRole{"support": {Members: []string{"ana@acme.test"}}},
			Actions:        []release.ShapeAdminAction{{Action: sealedAdminAction(), Workload: "api", Roles: []string{"support"}}},
			ManifestDigest: "sha256:" + rep64('e'),
		},
		AgentEvents: &release.ShapeAgentEvents{
			Env:    &release.ShapeAgentEventsRule{Enabled: true, Events: []string{"release.*", "issue.new"}},
			Alerts: map[string]release.ShapeAgentEventsRule{"HighErrorRate": {Enabled: true, MinSeverity: "critical"}},
		},
		Protection: []release.ShapeProtection{{
			Target: "web", Modes: []string{release.ProtectionBypassToken, release.ProtectionOrgMembers},
			SessionHours: 168, Source: release.ProtectionSourcePreviewDefault,
		}},
		Remediation:      []mlremediate.Policy{mlremediate.DefaultPolicy("prod-ctx")},
		Telemetry:        release.ShapeTelemetryOf([]telemetry.Target{hostedTelemetryTarget("api")}),
		TelemetryExports: []release.ShapeTelemetryExport{{Name: "honeycomb", Kind: release.TelemetryExportOTLP, Signals: []string{"traces"}, Endpoint: "https://api.honeycomb.io", Credential: "HONEYCOMB_HEADERS"}},
		Changes: map[string]release.ShapeChange{"new-checkout": {
			Type: release.ChangeTypeBool, Default: "control", Description: "Shorter checkout flow",
			Variants: map[string]json.RawMessage{"control": json.RawMessage(`false`), "treatment": json.RawMessage(`true`)},
		}},
		Evaluators: map[string]release.ShapeEvaluator{"helpfulness": sealTestEvaluator()},
	}
}

// sealTestEvaluator is a valid online evaluator: its rubric digest and
// version computed, as evaluatorsdecl.Load computes them.
func sealTestEvaluator() release.ShapeEvaluator {
	rubric := "Score 1 when the reply resolves the question.\n"
	sum := sha256.Sum256([]byte(rubric))
	e := release.ShapeEvaluator{
		Score:      release.ShapeEvaluatorScore{Name: "helpfulness", Type: release.EvaluatorScoreNumeric},
		Filter:     release.ShapeEvaluatorFilter{Operation: "chat"},
		Judge:      release.ShapeEvaluatorJudge{Model: "claude-haiku-4-5", Rubric: rubric, RubricPath: "evals/rubrics/helpfulness.md", RubricSHA256: hex.EncodeToString(sum[:])},
		SampleRate: 0.05,
	}
	e.Version = release.EvaluatorVersion(e)
	return e
}

// The release shape recorded on the ledger and the shape sealed in the bundle's
// config blob must say the same thing. A field that bundleShapeInputOf forgot
// (observability_policy, once) is recorded but never sealed, so the bundle a
// reconciler or the control plane reads silently lacks what the env declared.
func TestBundleSealsEveryShapeField(t *testing.T) {
	declared := fullyDeclaredShape()

	typ := reflect.TypeOf(declared)
	val := reflect.ValueOf(declared)
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		if _, excluded := bundleSealExclusions[name]; excluded {
			continue
		}
		if val.Field(i).IsZero() {
			t.Errorf("fullyDeclaredShape leaves Shape.%s zero: set it, or list it in bundleSealExclusions with the reason the bundle does not seal it", name)
		}
	}

	built, err := bundle.Build(context.Background(), bundle.BuildInput{
		Project:    "shop",
		Env:        "prod",
		Release:    "v1.0.0",
		Pins:       release.BundlePins{Images: map[string]string{"api": "sha256:" + rep64('1')}},
		Provenance: release.Provenance{Commit: rep40('c'), Tree: rep40('a')},
		Shape: bundleShapeInputOf(envShapeDoc{
			Project:   "shop",
			Env:       "prod",
			Shape:     declared,
			manifests: bundleTestStream,
		}),
		CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("bundle.Build: %v", err)
	}
	var doc release.BundleDoc
	if err := json.Unmarshal(built.ConfigBlob(), &doc); err != nil {
		t.Fatalf("decode the sealed config blob: %v", err)
	}

	want := declared.Canonical()
	sealed := reflect.ValueOf(doc.Shape)
	wantV := reflect.ValueOf(want)
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		if _, excluded := bundleSealExclusions[name]; excluded {
			continue
		}
		w, _ := json.Marshal(wantV.Field(i).Interface())
		g, _ := json.Marshal(sealed.Field(i).Interface())
		if string(w) != string(g) {
			t.Errorf("the bundle does not seal Shape.%s as declared:\n declared %s\n sealed   %s", name, w, g)
		}
	}
	for _, key := range []string{`"observability_policy"`, `"identity"`} {
		if !strings.Contains(string(built.ConfigBlob()), key) {
			t.Errorf("the config blob has no %s", key)
		}
	}
}

// sealedAdminAction is a full manifest entry (adminaction.Action) as the
// release shape records it: every field set, its schemas carrying the <, >
// and & a JSON encoder escapes, so the seal is shown to keep them — and
// their digest — intact.
func sealedAdminAction() adminaction.Action {
	req := json.RawMessage(`{"type":"object","description":"Refunds < 10 & > 0.","properties":{"orderId":{"type":"string"}}}`)
	resp := json.RawMessage(`{"type":"object","properties":{"card":{"type":"string","x-forge-redact":true}}}`)
	return adminaction.Action{
		ID: "acme.orders.v1.OrderService.RefundOrder", Procedure: "/acme.orders.v1.OrderService/RefundOrder",
		Service: "acme.orders.v1.OrderService", Method: "RefundOrder", Audience: "user",
		Label: "Refund order", Help: "Refunds an order to its card.", Subject: "orders",
		Fields:  []adminaction.Field{{Name: "order_id", JSONName: "orderId", Label: "Order", FromRow: "id", Hidden: true}},
		Confirm: adminaction.ConfirmTyped, Reason: adminaction.ReasonRequired,
		Idempotent: true, Impersonate: true, Dangerous: true, UserCallable: true, DryRun: true, Mutating: true,
		RequestSchema: req, ResponseSchema: resp, SchemaDigest: adminaction.SchemaDigest(req, resp),
	}
}
