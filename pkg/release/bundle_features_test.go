package release

import (
	"bufio"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/mlremediate"
	"github.com/reliant-labs/forge/pkg/telemetry"
)

func TestLimitInferenceServiceSkips(t *testing.T) {
	s := Shape{ReleaseHealth: &ShapeReleaseHealth{
		FailOn:   []string{HealthInferenceTTFT},
		Services: map[string]ShapeReleaseHealthService{"llm": {Skip: []string{HealthInferenceITL, HealthInferenceTTFT, HealthErrorRate}}},
	}}
	original, _ := json.Marshal(s)
	r := &BundleReader{Features: slices.DeleteFunc(BundleDocFeatures(), func(f string) bool { return f == BundleFeatureReleaseHealthInference })}
	got := r.LimitShape(s)
	if got.ReleaseHealth == nil || !slices.Equal(got.ReleaseHealth.Services["llm"].Skip, []string{HealthErrorRate}) || len(got.ReleaseHealth.FailOn) != 0 {
		t.Fatalf("inference policy not downgraded: %+v", got.ReleaseHealth)
	}
	after, _ := json.Marshal(s)
	if string(after) != string(original) {
		t.Fatal("LimitShape mutated its input")
	}
}

// bundleFeatureKeys is the document key paths each optional feature adds.
var bundleFeatureKeys = map[string][]string{
	BundleFeaturePlacementPrerequisites:          {"placement_prerequisites"},
	BundleFeatureCommitIdentity:                  {"provenance.commit_subject", "provenance.commit_author"},
	BundleFeatureObjectSummaries:                 {"objects"},
	BundleFeatureFrontendTelemetry:               {"shape.frontend_telemetry", "shape.observability_policy.retention"},
	BundleFeatureStoreSecrets:                    {"shape.store_secrets", "shape.generated_secrets", "shape.openbao", "shape.external_secrets_operators", "shape.control_plane_secrets[].delivery"},
	BundleFeatureReleaseHealth:                   {"shape.release_health"},
	BundleFeatureReleaseHealthBaseline:           {"shape.release_health.require_baseline"},
	BundleFeatureReleaseHealthRegressedMinEvents: {"shape.release_health.regressed_issue_min_events"},
	BundleFeatureReleaseHealthErrorRate:          {"shape.release_health.error_rate_min_errors", "shape.release_health.baseline_window_seconds"},
	BundleFeatureReleaseHealthAlertBaseline:      {"shape.release_health.alert_baseline_min_firings"},
	BundleFeatureReleaseHealthServices:           {"shape.release_health.services"},
	BundleFeatureReleaseHealthQuiet:              {"shape.release_health.quiet"},
	BundleFeatureUptimeChecks:                    {"shape.uptime_checks"},
	BundleFeatureUptimeCheckDefaultAlerts:        {"shape.uptime_checks[].default_alerts"},
	BundleFeatureUptimeCheckBackend:              {"shape.uptime_checks[].backend"},
	BundleFeatureReleaseProbes:                   {"shape.release_probes"},
	BundleFeatureDataAccess:                      {"shape.data_access"},
	BundleFeatureDatabaseDashboards:              {"shape.databases"},
	BundleFeatureDatabaseBranches:                {"shape.databases[].branch_from", "shape.databases[].branching"},
	BundleFeatureHealthGate:                      {"shape.delivery_policy.health_gate"},
	BundleFeatureDeclaredEnvs:                    {"declared_envs"},
	BundleFeatureShapePlacement:                  {"shape.workloads[].unit", "shape.host_infra"},
	BundleFeatureExternalDatabases:               {"shape.external_databases"},
	BundleFeatureExternalDatabaseTLS:             {"shape.external_databases[].ca_secret", "shape.external_databases[].ca_configmap", "shape.external_databases[].ca_key", "shape.external_databases[].tls_server_name"},
	BundleFeatureIdentitySignIn: {
		"shape.identity.owners", "shape.identity.owner_role", "shape.identity.signup", "shape.identity.methods",
		"shape.identity.passkey_rp_id", "shape.identity.social", "shape.identity.email", "shape.identity.dev_mail",
	},
	BundleFeatureIdentityCodeLifetime:        {"shape.identity.code_lifetime"},
	BundleFeatureIdentityUserIDFormat:        {"shape.identity.user_id_format"},
	BundleFeatureIdentitySocialApple:         {"shape.identity.social[].team_id", "shape.identity.social[].key_id"},
	BundleFeatureControlPlaneSecretObject:    {"shape.control_plane_secrets[].object"},
	BundleFeatureIdentityEmailSender:         {"shape.identity.email.sender"},
	BundleFeatureIdentities:                  {"shape.identities"},
	BundleFeatureIdentityClientApps:          {"shape.identity.client_apps", "shape.identity.applications[].login_origin_workload", "shape.identities[].client_apps", "shape.identities[].applications[].login_origin_workload"},
	BundleFeatureStorage:                     {"shape.buckets", "shape.data_access.storage"},
	BundleFeatureQueryComponent:              {"shape.data_access.component"},
	BundleFeaturePromotionChecks:             {"shape.delivery_policy.required_gates", "shape.delivery_policy.approval_hook"},
	BundleFeatureLicenseGate:                 {"shape.delivery_policy.license_gate"},
	BundleFeatureSigningPublicKey:            {"shape.delivery_policy.signing.public_key"},
	BundleFeatureSigningControlPlaneVerifies: {"shape.delivery_policy.signing.control_plane_verifies"},
	BundleFeatureSigningRegistryCredentials:  {"shape.delivery_policy.signing.registry_credentials"},
	BundleFeatureAnalyticsPrivacy:            {"shape.observability_policy.analytics"},
	BundleFeaturePreview:                     {"shape.preview"},
	BundleFeatureGenAIContent:                {"shape.observability_policy.genai_content"},
	BundleFeatureChanges:                     {"shape.changes"},
	BundleFeatureChangePreviewURL:            {"shape.changes{}.preview_url"},
	BundleFeatureEvaluators:                  {"shape.evaluators"},
	BundleFeatureChangePrompts:               {"shape.changes{}.prompts"},
	BundleFeatureChangePublic:                {"shape.changes{}.public"},
	BundleFeatureAccessTokenSecrets:          {"shape.generated_secrets[].scopes", "shape.generated_secrets[].ttl_days"},
	BundleFeatureStatusPage:                  {"shape.status_page"},
	BundleFeatureStatusPageTheme:             {"shape.status_page.theme"},
	BundleFeatureReleaseURLs:                 {"shape.hosted_frontends"},
	BundleFeatureAgentEvents:                 {"shape.agent_events"},
	BundleFeatureProtection:                  {"shape.protection"},
	BundleFeatureRemediation:                 {"shape.remediation"},
	BundleFeatureTelemetry:                   {"shape.telemetry"},
	BundleFeatureTelemetryExports:            {"shape.telemetry_exports"},
	BundleFeatureVulnScopedExemptions:        {"shape.delivery_policy.vuln_gate.scoped_exemptions"},
	BundleFeatureDeployFreeze:                {"shape.delivery_policy.freeze"},
	BundleFeaturePromotionSoak:               {"shape.delivery_policy.health_gate.min_soak", "shape.delivery_policy.health_gate.require"},
	BundleFeatureApprovalRules: {
		"shape.delivery_policy.approvals.approver_roles", "shape.delivery_policy.approvals.requester_counts",
		"shape.delivery_policy.approvals.expires", "shape.delivery_policy.approvals.exempt_rollback",
	},
	BundleFeatureSlos:              {"shape.slos"},
	BundleFeatureErrorBudget:       {"shape.delivery_policy.error_budget"},
	BundleFeatureAdminActions:      {"shape.admin_actions"},
	BundleFeatureDoraPolicy:        {"shape.delivery_policy.dora"},
	BundleFeatureWorkloadTestLanes: {"shape.workloads[].test_lanes"},
	// A layer feature: it adds BundleServiceCatalogPath to the manifests
	// layer and no document key.
	BundleFeatureServiceCatalog: {},
	// A layer feature: it adds runbooks/ (BundleRunbooksPath) to the
	// manifests layer and no document key.
	BundleFeatureRunbooks: {},
	// A value feature: it adds the funnel by values "visitor" and "person"
	// under shape.frontend_telemetry and no key.
	BundleFeatureFunnelPerson: {},
	// A value feature: it adds the changed_op_* codes to
	// shape.release_health.fail_on and no key.
	BundleFeatureReleaseHealthChangedOps: {},
	// Also a value feature: it adds the seo_regressed and a11y_regressed
	// codes to shape.release_health.fail_on, beside their two thresholds.
	BundleFeatureReleaseHealthSiteAudit: {"shape.release_health.seo_max_score_drop", "shape.release_health.a11y_max_score_drop"},
	// A value feature: it adds the ai_* codes to
	// shape.release_health.fail_on and no key.
	BundleFeatureReleaseHealthAI: {},
	// A value feature: it adds the inference_* codes to
	// shape.release_health.fail_on and no key.
	BundleFeatureReleaseHealthInference: {},
	// A value feature: it adds ai_cost, ai_score and ai_feedback to
	// shape.release_health.fail_on (and ai_cost to a service's skip) and no
	// key.
	BundleFeatureReleaseHealthAIOutcomes: {},
}

// snapshotKeys are not features: a snapshot bundle is its own schema, gated
// on the server's snapshot capability (see bundle_features.go), and its
// layered form on CapabilitySnapshotLayer.
var snapshotKeys = []string{"snapshot", "snapshot_digest", "snapshot_layer"}

// legacyBundleDocKeys is the key-path fixture of the decoder every control
// plane built before forge#850 runs (forge ee3bded4).
func legacyBundleDocKeys(t *testing.T) []string {
	t.Helper()
	f, err := os.Open("testdata/bundle_doc_keys.ee3bded4.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var keys []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" && !strings.HasPrefix(line, "#") {
			keys = append(keys, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return keys
}

func underAny(path string, prefixes []string) bool {
	for _, p := range prefixes {
		if path == p || strings.HasPrefix(path, p+".") || strings.HasPrefix(path, p+"[]") || strings.HasPrefix(path, p+"{}") {
			return true
		}
	}
	return false
}

// TestEveryBundleDocAdditionIsAFeature: every key path BundleDoc gained since
// the legacy decoder is owned by a declared feature, so a field added to the
// document cannot reach an older control plane unannounced — the way
// forge#850's commit_subject did.
func TestEveryBundleDocAdditionIsAFeature(t *testing.T) {
	legacy := legacyBundleDocKeys(t)
	var owned []string
	for _, f := range BundleDocFeatures() {
		keys, ok := bundleFeatureKeys[f]
		if !ok {
			t.Errorf("feature %q has no key paths in bundleFeatureKeys", f)
		}
		owned = append(owned, keys...)
	}
	for _, p := range bundleDocKeyPaths(reflect.TypeFor[BundleDoc]()) {
		if slices.Contains(legacy, p) || underAny(p, owned) || underAny(p, snapshotKeys) {
			continue
		}
		t.Errorf("BundleDoc key %q is new since the legacy decoder (forge ee3bded4) and belongs to no feature.\n\n"+
			"Every control plane that predates it refuses the whole bundle with `unknown field`. Add a "+
			"feature for it in bundle_features.go (BundleDocFeatures, BundleReader.Limit, bundleFeatureKeys).", p)
	}
	for _, p := range legacy {
		if !slices.Contains(bundleDocKeyPaths(reflect.TypeFor[BundleDoc]()), p) {
			t.Errorf("BundleDoc no longer has key %q, which the legacy fixture names; a removal is not a feature — regenerate the fixture only for a new baseline", p)
		}
	}
}

// signInIdentity is a hosted identity using every v2 sign-in field a hosted
// instance can (DevMail is the host runtime's).
func signInIdentity() *ShapeIdentity {
	return &ShapeIdentity{
		Name: "identity", Runtime: IdentityRuntimeHosted, Login: ShapeIdentityLogin{Mode: IdentityLoginNative},
		Roles:       []ShapeIdentityRole{{Key: "owner", MembersFrom: IdentityMembersConsole}},
		Owners:      []string{"founder@acme.test"},
		OwnerRole:   "owner",
		Signup:      &ShapeIdentitySignup{Mode: IdentitySignupDomain, Domains: []string{"acme.test"}, Role: "owner"},
		Methods:     []string{IdentityMethodMagicLink, IdentityMethodPasskey, IdentityMethodPassword},
		PasskeyRPID: "acme.test",
		Social:      []ShapeIdentitySocial{{Type: IdentitySocialGoogle, ClientID: "1.apps.googleusercontent.com", ClientSecretSecret: "GOOGLE_CLIENT_SECRET", Scopes: []string{"email", "openid", "profile"}}},
		Email:       &ShapeIdentityEmail{Delivery: IdentityMailPlatform, FromName: "Acme", FromLocal: "no-reply", ReplyTo: "help@acme.test"},
	}
}

func fullBundleDoc() BundleDoc {
	api := obj("Deployment", "api", "a")
	return BundleDoc{
		Schema: BundleSchema, Project: "cp", Env: "prod", Release: "v1",
		ConfigDigest: digest("c"),
		Pins:         BundlePins{Images: map[string]string{"api": digest("a")}},
		Provenance: Provenance{
			Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40), ForgeVersion: "v0.1.46",
			CommitSubject: "fix(boot): shared state converges in admin-server only", CommitAuthor: "Reliant",
		},
		Shape: Shape{
			Kind: EnvSelfManaged, Objects: []ShapeObject{api},
			Workloads: []ShapeWorkload{{Name: "api", Runtime: "cluster", Cluster: "ctx", Unit: "base", TestLanes: []ShapeTestLane{{Name: "unit", Required: true}}}},
			Units:     []ShapeUnit{{Name: "base", Applier: UnitApplierHub}},
			HostInfra: true,
			ObservabilityPolicy: &ShapeObservabilityPolicy{Enabled: true, Retention: &ShapeRetention{ReplayDays: 7, ErrorsDays: 30, ProductEventsDays: 90},
				GenAIContent: &ShapeGenAIContent{Messages: true, Sample: 0.25, MaxAttributeBytes: 65536, RetentionDays: 14, Redact: []string{`(?i)ssn:\s*\d{3}-\d{2}-\d{4}`}}},
			FrontendTelemetry: []ShapeFrontendTelemetry{{
				Frontend: "web", Sourcemaps: SourcemapsOff, ErrorsIgnore: []string{"AbortError"},
				Funnels: []ShapeFunnel{{ID: "onboarding", Steps: []string{"a", "b"}, Window: "1h", By: "session"}},
			}},
			StoreSecrets:             []ShapeStoreSecret{{Cluster: "ctx", Namespace: "app", Store: StoreHosted, Names: []string{"STRIPE_KEY"}}},
			GeneratedSecrets:         []ShapeGeneratedSecret{{Store: StoreHosted, Kind: "random", Names: []string{"STRIPE_KEY"}}},
			OpenBao:                  &ShapeOpenBao{Name: "openbao", Namespace: "openbao", Cluster: "ctx", Image: "openbao:2"},
			ExternalSecretsOperators: []ShapeExternalSecretsOperator{{Cluster: "ctx", Namespace: "external-secrets", Version: "2.13.0"}},
			ControlPlaneSecrets:      []ShapeControlPlaneSecret{{Name: "reliant-otel-auth", Namespace: "app", Cluster: "ctx", ConnectedCluster: "c", Kind: ControlPlaneSecretTelemetryToken, Delivery: ControlPlaneSecretDeliveryStore}},
			DataAccess:               &ShapeDataAccess{DBQuery: DBQueryDeny, Storage: StorageAudited},
			ReleaseHealth:            &ShapeReleaseHealth{WindowSeconds: 1800, MinRequests: 100, MaxErrorRateIncrease: 0.02, MaxP95Ratio: 2, NewIssueMinEvents: 5, FailOn: []string{HealthErrorRate}, Quiet: QuietHealthChecks},
			UptimeChecks:             []ShapeUptimeCheck{{Name: "web", Target: "web", Method: "GET", IntervalSeconds: 60, TimeoutSeconds: 10, DefaultAlerts: new(bool), Backend: "app/web:8080", Source: UptimeSourceDefault}},
			ReleaseProbes:            []ShapeReleaseProbe{{Target: "web", Kind: ReleaseProbeKindFrontend, Paths: []string{"/"}, Method: "GET", RatePerMin: 4, TimeoutSeconds: 10, Source: ReleaseProbeSourceDefault}},
			Databases:                []ShapeDatabase{{Name: "orders", Dashboards: &ShapeDatabaseDashboards{Enabled: true, RowCap: 500, TimeoutMs: 3000, MaxConcurrency: 1}}},
			ExternalDatabases:        []ShapeExternalDatabase{{Name: "ledger", Cluster: "ctx", Namespace: "app", Service: "pgbouncer", Database: "ledger", Username: "ledger_ro", PasswordSecret: "ledger-ro", PasswordKey: "password", SSLMode: ExternalDatabaseSSLRequire}},
			DeliveryPolicy:           healthGatedPolicy(),
			Identity:                 signInIdentity(),
			Buckets:                  []ShapeBucket{{Name: "uploads", RuntimeKind: BucketRuntimeHosted}},
			Preview:                  &ShapePreview{Of: "preview", ExpiresAt: "2026-12-01T00:00:00Z", Source: "pr-12"},
			Changes:                  map[string]ShapeChange{"new-checkout": checkoutChange()},
			StatusPage:               statusPage(),
			HostedFrontends:          []ShapeHostedFrontend{{Frontend: "web", ReleaseURLs: new(bool)}},
			Slos:                     []ShapeSlo{{Workload: "api", Name: "availability", Service: "api", Kind: SloKindAvailability, Target: 0.999, WindowDays: 28, MinRequests: 100}},
			AdminActions:             &ShapeAdminActions{Enabled: true, Port: DefaultAdminPort, RatePerMinute: DefaultAdminRatePerMinute, BulkMaxRows: DefaultAdminBulkMaxRows, KeyGeneration: 1, Actions: []ShapeAdminAction{}},
			AgentEvents:              &ShapeAgentEvents{Env: &ShapeAgentEventsRule{Enabled: true, Events: []string{"issue.*"}}},
			Remediation:              []mlremediate.Policy{mlremediate.DefaultPolicy("k3d-demo")},
			Telemetry:                ShapeTelemetryOf([]telemetry.Target{hostedTarget("api")}),
			TelemetryExports:         []ShapeTelemetryExport{{Name: "honeycomb", Kind: TelemetryExportOTLP, Signals: []string{"logs", "traces"}, Endpoint: "https://api.honeycomb.io", Credential: "HONEYCOMB_HEADERS"}},
		},
		Objects: []ObjectSummary{{Key: api.Key(), Summary: "2 replicas · containers api"}},
		DeclaredEnvs: []DeclaredEnv{
			{Name: "dev", Lifecycle: DeclaredLifecycleLocal, Destination: DeclaredDestinationCompose},
			{Name: "prod", Destination: DeclaredDestinationCluster, ControlPlaneKind: string(EnvSelfManaged)},
		},
		CreatedAt: time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC),
	}
}

// TestAnOldReaderGetsADocumentItsDecoderAccepts: a reader that names no
// feature — a control plane that predates GetCapabilities, or the
// capability — gets a document every key of which the legacy strict decoder
// knows. The unlimited document is the control: it must stray, or the
// fixture proves nothing.
func TestAnOldReaderGetsADocumentItsDecoderAccepts(t *testing.T) {
	legacy := legacyBundleDocKeys(t)
	full := fullBundleDoc()

	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	strays, err := unknownKeyPaths(raw, legacy)
	if err != nil {
		t.Fatal(err)
	}
	strayRoots := map[string]bool{}
	for _, p := range strays {
		strayRoots[p] = true
	}
	for _, want := range []string{"objects", "provenance.commit_author", "provenance.commit_subject", "shape.frontend_telemetry", "shape.observability_policy.retention", "shape.observability_policy.genai_content", "shape.store_secrets", "shape.generated_secrets", "shape.openbao", "shape.external_secrets_operators", "shape.control_plane_secrets[].delivery", "shape.release_health", "shape.uptime_checks", "shape.release_probes", "shape.databases", "shape.external_databases", "shape.delivery_policy.health_gate", "declared_envs", "shape.workloads[].unit", "shape.host_infra", "shape.identity.owners", "shape.identity.owner_role", "shape.identity.signup", "shape.identity.methods", "shape.identity.passkey_rp_id", "shape.identity.social", "shape.identity.email", "shape.telemetry", "shape.telemetry_exports"} {
		if !strayRoots[want] {
			t.Fatalf("the full document does not stray at %q (strays %v): the fixture or the doc helper no longer exercises it", want, strays)
		}
	}
	for _, want := range []string{"shape.slos", "shape.delivery_policy.error_budget", "shape.delivery_policy.dora", "shape.workloads[].test_lanes", "shape.delivery_policy.freeze", "shape.delivery_policy.approvals.approver_roles", "shape.delivery_policy.approvals.expires", "shape.delivery_policy.approvals.exempt_rollback"} {
		if !strayRoots[want] {
			t.Fatalf("the full document does not stray at %q (strays %v): the fixture no longer exercises it", want, strays)
		}
	}
	if !strayRoots["shape.changes"] {
		t.Fatalf("the full document does not stray at shape.changes (strays %v): the fixture no longer exercises it", strays)
	}
	if !strayRoots["shape.status_page"] {
		t.Fatalf("the full document does not stray at shape.status_page (strays %v): the fixture no longer exercises it", strays)
	}
	if !strayRoots["shape.hosted_frontends"] {
		t.Fatalf("the full document does not stray at shape.hosted_frontends (strays %v): the fixture no longer exercises it", strays)
	}
	if !strayRoots["shape.admin_actions"] {
		t.Fatalf("the full document does not stray at shape.admin_actions (strays %v): the fixture no longer exercises it", strays)
	}
	if !strayRoots["shape.agent_events"] {
		t.Fatalf("the full document does not stray at shape.agent_events (strays %v): the fixture no longer exercises it", strays)
	}
	if !strayRoots["shape.buckets"] {
		t.Fatalf("the full document does not stray at shape.buckets (strays %v): the fixture no longer exercises it", strays)
	}

	limited := (&BundleReader{}).Limit(full)
	raw, err = json.Marshal(limited)
	if err != nil {
		t.Fatal(err)
	}
	if strays, err := unknownKeyPaths(raw, legacy); err != nil || len(strays) != 0 {
		t.Fatalf("a document for a reader with no features carries keys the legacy decoder refuses: %v (err %v).\n\n"+
			"That is `RecordBundle: bundle document: json: unknown field` on every control plane built before forge#850.", strays, err)
	}
	var top struct {
		Objects    *json.RawMessage           `json:"objects"`
		Provenance map[string]json.RawMessage `json:"provenance"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	_, subject := top.Provenance["commit_subject"]
	_, author := top.Provenance["commit_author"]
	if top.Objects != nil || subject || author {
		t.Errorf("the limited document still carries a forge#850 key, even empty (objects=%v subject=%v author=%v); an empty key is still an unknown key",
			top.Objects != nil, subject, author)
	}
	// What it keeps is still a valid document for THIS decoder.
	if _, err := DecodeBundleDoc(raw); err != nil {
		t.Fatalf("the limited document no longer decodes: %v", err)
	}
	wantShape := full.Shape
	wantShape.FrontendTelemetry = nil
	wantShape.StoreSecrets, wantShape.GeneratedSecrets, wantShape.OpenBao, wantShape.ExternalSecretsOperators = nil, nil, nil, nil
	wantShape.ReleaseHealth = nil
	wantShape.UptimeChecks = nil
	wantShape.ReleaseProbes = nil
	wantShape.DataAccess = nil
	wantShape.Databases = nil
	wantShape.ExternalDatabases = nil
	wantShape.HostInfra = false
	wantShape.Workloads = []ShapeWorkload{full.Shape.Workloads[0]}
	wantShape.Workloads[0].Unit = ""
	wantShape.Workloads[0].TestLanes = nil
	wantShape.Buckets = nil
	wantShape.Preview = nil
	wantShape.Changes = nil
	wantShape.StatusPage = nil
	wantShape.HostedFrontends = nil
	wantShape.AdminActions = nil
	wantShape.AgentEvents = nil
	wantShape.Remediation = nil
	wantShape.Telemetry = nil
	wantShape.TelemetryExports = nil
	wantShape.Slos = nil
	gateless := *full.Shape.DeliveryPolicy
	gateless.HealthGate, gateless.RequiredGates, gateless.ApprovalHook, gateless.Freeze, gateless.ErrorBudget, gateless.Dora = nil, nil, nil, nil, nil, nil
	gateless.Approvals = gateless.Approvals.withoutRules()
	wantShape.DeliveryPolicy = &gateless
	wantShape.Identity = &ShapeIdentity{Name: full.Shape.Identity.Name, Runtime: full.Shape.Identity.Runtime, Login: full.Shape.Identity.Login, Roles: full.Shape.Identity.Roles}
	wantShape.ControlPlaneSecrets = []ShapeControlPlaneSecret{full.Shape.ControlPlaneSecrets[0]}
	wantShape.ControlPlaneSecrets[0].Delivery = ""
	pol := *wantShape.ObservabilityPolicy
	pol.Retention, pol.GenAIContent = nil, nil
	wantShape.ObservabilityPolicy = &pol
	if limited.Provenance.Commit != full.Provenance.Commit || !reflect.DeepEqual(limited.Shape, wantShape) {
		t.Fatalf("Limit removed more than the optional features:\n got %+v\nwant %+v", limited.Shape, wantShape)
	}
	if limited.DeclaredEnvs != nil {
		t.Errorf("a reader with no features was sent the declared-env catalog: %+v", limited.DeclaredEnvs)
	}
	if full.Shape.FrontendTelemetry == nil || full.Shape.ObservabilityPolicy.Retention == nil || full.Shape.DeliveryPolicy.HealthGate == nil ||
		full.Shape.Workloads[0].Unit == "" || !full.Shape.HostInfra || len(full.DeclaredEnvs) != 2 || len(full.Shape.Identity.Owners) != 1 {
		t.Fatal("Limit modified the document it was given")
	}
}

// TestANewReaderGetsTheFullDocument: a reader that names every feature, and
// the nil reader (this forge's own machine ledger), get the document whole.
// Every feature includes the hand-advertised CapabilityCollectsTelemetry:
// decoding the hosted telemetry targets alone is not enough to be sent them
// (TestHostedTelemetryNeedsTheCollectsCapability).
func TestANewReaderGetsTheFullDocument(t *testing.T) {
	full := fullBundleDoc()
	for name, r := range map[string]*BundleReader{
		"every feature": {Features: append(BundleDocFeatures(), CapabilityCollectsTelemetry)},
		"nil reader":    nil,
	} {
		if got := r.Limit(full); !reflect.DeepEqual(got, full) {
			t.Errorf("%s: Limit changed the document:\n%+v\n%+v", name, got, full)
		}
	}
	partial := (&BundleReader{Features: []string{BundleFeatureObjectSummaries}}).Limit(full)
	if len(partial.Objects) != 1 || partial.Provenance.CommitSubject != "" || partial.Provenance.CommitAuthor != "" {
		t.Errorf("a reader of object summaries only: %+v", partial)
	}
	telemetry := (&BundleReader{Features: []string{BundleFeatureFrontendTelemetry}}).Limit(full)
	if len(telemetry.Shape.FrontendTelemetry) != 1 || telemetry.Shape.ObservabilityPolicy.Retention == nil || telemetry.Objects != nil || telemetry.Shape.StoreSecrets != nil {
		t.Errorf("a reader of frontend telemetry only: %+v", telemetry)
	}
	stores := (&BundleReader{Features: []string{BundleFeatureStoreSecrets}}).Limit(full)
	if len(stores.Shape.StoreSecrets) != 1 || stores.Shape.OpenBao == nil || len(stores.Shape.ExternalSecretsOperators) != 1 || stores.Shape.FrontendTelemetry != nil || stores.Shape.DataAccess != nil || stores.Shape.ControlPlaneSecrets[0].Delivery != ControlPlaneSecretDeliveryStore {
		t.Errorf("a reader of store secrets only: %+v", stores)
	}
	uptime := (&BundleReader{Features: []string{BundleFeatureUptimeChecks}}).Limit(full)
	if len(uptime.Shape.UptimeChecks) != 1 || uptime.Shape.ReleaseHealth != nil || uptime.Shape.StoreSecrets != nil || uptime.Shape.FrontendTelemetry != nil {
		t.Errorf("a reader of uptime checks only: %+v", uptime)
	}
	// A reader of uptime checks that predates default_alerts gets the check
	// without the key (its prober decodes checks strictly); the alert
	// decision is already in the shape's alerts.
	if uptime.Shape.UptimeChecks[0].DefaultAlerts != nil || full.Shape.UptimeChecks[0].DefaultAlerts == nil {
		t.Errorf("default_alerts: sent %v to a reader without %s (input kept %v)", uptime.Shape.UptimeChecks[0].DefaultAlerts, BundleFeatureUptimeCheckDefaultAlerts, full.Shape.UptimeChecks[0].DefaultAlerts)
	}
	quiet := (&BundleReader{Features: []string{BundleFeatureUptimeChecks, BundleFeatureUptimeCheckDefaultAlerts}}).Limit(full)
	if len(quiet.Shape.UptimeChecks) != 1 || quiet.Shape.UptimeChecks[0].AlertsArmed() {
		t.Errorf("a reader of default_alerts lost the opt-out: %+v", quiet.Shape.UptimeChecks)
	}
	// The backend is withheld the same way, and independently of default_alerts.
	if uptime.Shape.UptimeChecks[0].Backend != "" || quiet.Shape.UptimeChecks[0].Backend != "" || full.Shape.UptimeChecks[0].Backend == "" {
		t.Errorf("backend: sent %q / %q to readers without %s (input kept %q)", uptime.Shape.UptimeChecks[0].Backend, quiet.Shape.UptimeChecks[0].Backend, BundleFeatureUptimeCheckBackend, full.Shape.UptimeChecks[0].Backend)
	}
	grouped := (&BundleReader{Features: []string{BundleFeatureUptimeChecks, BundleFeatureUptimeCheckBackend}}).Limit(full)
	if c := grouped.Shape.UptimeChecks[0]; c.Backend != "app/web:8080" || c.DefaultAlerts != nil {
		t.Errorf("a reader of backend only: %+v", c)
	}
	probes := (&BundleReader{Features: []string{BundleFeatureReleaseProbes}}).Limit(full)
	if len(probes.Shape.ReleaseProbes) != 1 || probes.Shape.UptimeChecks != nil || probes.Shape.ReleaseHealth != nil {
		t.Errorf("a reader of release probes only: %+v", probes.Shape)
	}
	dashboards := (&BundleReader{Features: []string{BundleFeatureDatabaseDashboards}}).Limit(full)
	if len(dashboards.Shape.Databases) != 1 || dashboards.Shape.UptimeChecks != nil || dashboards.Shape.ReleaseProbes != nil || dashboards.Shape.StoreSecrets != nil || dashboards.Shape.DataAccess != nil {
		t.Errorf("a reader of database dashboards only: %+v", dashboards)
	}
	external := (&BundleReader{Features: []string{BundleFeatureExternalDatabases}}).Limit(full)
	if len(external.Shape.ExternalDatabases) != 1 || external.Shape.Databases != nil || external.Shape.DataAccess != nil {
		t.Errorf("a reader of external databases only: %+v", external.Shape)
	}
	signIn := (&BundleReader{Features: []string{BundleFeatureIdentitySignIn}}).Limit(full)
	if !reflect.DeepEqual(signIn.Shape.Identity, full.Shape.Identity) || signIn.Shape.StoreSecrets != nil || signIn.Shape.HostInfra {
		t.Errorf("a reader of identity sign-in only: %+v", signIn.Shape.Identity)
	}
	gate := (&BundleReader{Features: []string{BundleFeatureHealthGate}}).Limit(full)
	if gate.Shape.DeliveryPolicy == nil || gate.Shape.DeliveryPolicy.HealthGate == nil || gate.Shape.ReleaseHealth != nil || gate.Shape.StoreSecrets != nil {
		t.Errorf("a reader of the health gate only: %+v", gate.Shape.DeliveryPolicy)
	}
	if noGate := (&BundleReader{Features: []string{BundleFeatureReleaseHealth}}).Limit(full); noGate.Shape.DeliveryPolicy.HealthGate != nil {
		t.Errorf("a reader without the health gate feature was sent the gate")
	}
	health := (&BundleReader{Features: []string{BundleFeatureReleaseHealth}}).Limit(full)
	if health.Shape.ReleaseHealth == nil || health.Shape.StoreSecrets != nil || health.Shape.FrontendTelemetry != nil {
		t.Errorf("a reader of release health only: %+v", health)
	}
	access := (&BundleReader{Features: []string{BundleFeatureDataAccess}}).Limit(full)
	if access.Shape.DataAccess == nil || access.Shape.DataAccess.DBQuery != DBQueryDeny || access.Shape.StoreSecrets != nil || access.Shape.FrontendTelemetry != nil || access.Shape.ReleaseHealth != nil {
		t.Errorf("a reader of data access only: %+v", access)
	}
	catalog := (&BundleReader{Features: []string{BundleFeatureDeclaredEnvs}}).Limit(full)
	if len(catalog.DeclaredEnvs) != 2 || catalog.Objects != nil || catalog.Shape.HostInfra || catalog.Shape.Workloads[0].Unit != "" {
		t.Errorf("a reader of the declared-env catalog only: %+v", catalog)
	}
	placement := (&BundleReader{Features: []string{BundleFeatureShapePlacement}}).Limit(full)
	if !placement.Shape.HostInfra || placement.Shape.Workloads[0].Unit != "base" || placement.DeclaredEnvs != nil || placement.Shape.StoreSecrets != nil {
		t.Errorf("a reader of shape placement only: %+v", placement.Shape)
	}
	storage := (&BundleReader{Features: []string{BundleFeatureStorage, BundleFeatureDataAccess}}).Limit(full)
	if len(storage.Shape.Buckets) != 1 || storage.Shape.DataAccess == nil || storage.Shape.DataAccess.Storage != StorageAudited || storage.Shape.Databases != nil {
		t.Errorf("a reader of storage and data access: %+v", storage.Shape)
	}
	// A reader of data access that predates storage gets db_query alone: its
	// strict decoder refuses the storage key, and an absent one reads as
	// db_query's, the fallback the field defines.
	if access := (&BundleReader{Features: []string{BundleFeatureDataAccess}}).Limit(full); access.Shape.Buckets != nil ||
		access.Shape.DataAccess == nil || access.Shape.DataAccess.Storage != "" || access.Shape.DataAccess.DBQuery != DBQueryDeny {
		t.Errorf("a reader of data access without storage: buckets %+v, data access %+v", access.Shape.Buckets, access.Shape.DataAccess)
	}
	if full.Shape.DataAccess.Storage != StorageAudited {
		t.Fatal("Limit modified the data access of the document it was given")
	}
	if full.Shape.ControlPlaneSecrets[0].Delivery != ControlPlaneSecretDeliveryStore {
		t.Fatal("Limit modified the control-plane secrets of the document it was given")
	}
}

// healthGatedPolicy is the default delivery policy with a declared health gate:
// the one non-default part of it, so the gate is what makes it recorded.
func healthGatedPolicy() *ShapeDeliveryPolicy {
	p := DefaultDeliveryPolicy()
	p.HealthGate = &ShapeHealthGate{Mode: DeliveryEnforce, After: []string{"staging"}}
	p.RequiredGates = &ShapeRequiredGates{Mode: DeliveryEnforce, Names: []string{"e2e"}}
	p.ApprovalHook = &ShapeApprovalHook{Mode: DeliveryEnforce, URL: "https://approvals.acme.test/forge", TimeoutSeconds: 10}
	// The promotion controls (delivery_controls.go): a soak, a freeze and
	// approvals rules, which stay valid with the rules stripped (two named
	// approvers).
	p.HealthGate.MinSoak, p.HealthGate.Require = "1h", HealthGateRequireRan
	p.Freeze = &ShapeFreeze{Mode: DeliveryEnforce, AllowRollback: true, Override: FreezeOverrideReason, Windows: []ShapeFreezeWindow{
		{Name: "weekend", Reason: "no weekend deploys", Timezone: "America/New_York", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"},
	}}
	// DORA's definitions: never refused, stripped for a reader that does not
	// decode them.
	p.Dora = &ShapeDoraPolicy{CountAsFailure: []string{DoraFailureObsCheckRegressed, DoraFailureRollback}, FailureWindow: "48h", RestoreSources: []string{DoraRestoreReleaseLedger}}
	p.Approvals = ShapeApprovals{Mode: DeliveryEnforce, Required: 2, Approvers: []string{"ana@acme.test", "bo@acme.test"}, ApproverRoles: []string{ApprovalRoleAdmin}, Expires: "72h", ExemptRollback: true}
	// The error budget (slo.go), over fullBundleDoc's one SLO.
	p.ErrorBudget = &ShapeErrorBudget{Mode: DeliveryEnforce, Slos: []string{"api/*"}, BlockOn: []string{"critical"}, Freeze: ErrorBudgetFreezeFeatures, OnThin: ErrorBudgetOnThinPass}
	return &p
}

// TestPromotionChecksAreAFeature: the required gates and the approval hook
// reach only a reader that enforces them, and an ENFORCING one is named by
// UnenforcedChecks for any other, so the declaration can refuse rather than
// let a declared refusal silently become nothing.
func TestPromotionChecksAreAFeature(t *testing.T) {
	full := fullBundleDoc()
	with := (&BundleReader{Features: []string{BundleFeaturePromotionChecks}}).Limit(full)
	if with.Shape.DeliveryPolicy.RequiredGates == nil || with.Shape.DeliveryPolicy.ApprovalHook == nil || with.Shape.DeliveryPolicy.HealthGate != nil {
		t.Errorf("a reader of promotion checks only: %+v", with.Shape.DeliveryPolicy)
	}
	old := &BundleReader{Features: []string{BundleFeatureHealthGate}}
	without := old.Limit(full)
	if without.Shape.DeliveryPolicy.RequiredGates != nil || without.Shape.DeliveryPolicy.ApprovalHook != nil {
		t.Errorf("a reader without the feature was sent the checks: %+v", without.Shape.DeliveryPolicy)
	}
	if got := old.UnenforcedChecks(full.Shape); !reflect.DeepEqual(got, []string{"required_gates", "approval_hook"}) {
		t.Errorf("UnenforcedChecks = %v, want both", got)
	}
	// Decoding every feature is not enforcing: a control plane advertises
	// BundleDocFeatures verbatim on a pin bump, whether or not its promote
	// judges the checks.
	if slices.Contains(BundleDocFeatures(), CapabilityEnforcesPromotionChecks) {
		t.Errorf("BundleDocFeatures claims %s; a control plane adds enforcement by hand", CapabilityEnforcesPromotionChecks)
	}
	if got := (&BundleReader{Features: BundleDocFeatures()}).UnenforcedChecks(full.Shape); !reflect.DeepEqual(got, []string{"required_gates", "approval_hook"}) {
		t.Errorf("a reader that only decodes them: UnenforcedChecks = %v, want both", got)
	}
	enforcer := &BundleReader{Features: append(BundleDocFeatures(), CapabilityEnforcesPromotionChecks)}
	if got := enforcer.UnenforcedChecks(full.Shape); got != nil {
		t.Errorf("a reader that enforces them: UnenforcedChecks = %v", got)
	}
	audit := full.Shape
	pol := *audit.DeliveryPolicy
	pol.RequiredGates = &ShapeRequiredGates{Mode: DeliveryAudit, Names: []string{"e2e"}}
	pol.ApprovalHook = &ShapeApprovalHook{Mode: DeliveryAudit, URL: "https://a.test", TimeoutSeconds: 5}
	audit.DeliveryPolicy = &pol
	if got := old.UnenforcedChecks(audit); got != nil {
		t.Errorf("audit refuses nothing, so nothing is unenforced: %v", got)
	}
}
