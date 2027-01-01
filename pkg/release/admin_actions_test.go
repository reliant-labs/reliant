package release

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	adminaction "github.com/reliant-labs/forge/pkg/adminaction/manifest"
)

// adminPolicy is an enabled admin-actions policy at its defaults.
func adminPolicy() *ShapeAdminActions {
	return &ShapeAdminActions{
		Enabled: true, Port: DefaultAdminPort, RatePerMinute: DefaultAdminRatePerMinute,
		BulkMaxRows: DefaultAdminBulkMaxRows, KeyGeneration: 1, Actions: []ShapeAdminAction{},
	}
}

// manifestAction is a valid manifest entry for procedure
// ("/pkg.Service/Method") declaring roles and a bulk bound.
func manifestAction(procedure string, bulk int, roles ...string) adminaction.Action {
	full := strings.TrimPrefix(procedure, "/")
	svc, method, _ := strings.Cut(full, "/")
	req := json.RawMessage(`{"type":"object","description":"refunds < 10 & > 0","properties":{"orderId":{"type":"string"}}}`)
	resp := json.RawMessage(`{"type":"object","properties":{"card":{"type":"string","x-forge-redact":true}}}`)
	return adminaction.Action{
		ID: svc + "." + method, Procedure: procedure, Service: svc, Method: method, Audience: "user",
		Label: method, Help: "Runs " + method + ".", Roles: roles, Subject: "orders",
		Fields:  []adminaction.Field{{Name: "order_id", JSONName: "orderId", FromRow: "id", Hidden: true}},
		Confirm: adminaction.ConfirmClick, Reason: adminaction.ReasonRequired, Idempotent: true, DryRun: true,
		BulkMaxRows: bulk, Mutating: true,
		RequestSchema: req, ResponseSchema: resp, SchemaDigest: adminaction.SchemaDigest(req, resp),
	}
}

// decl is an action of the manifest and the env's workloads serving it.
func decl(procedure string, bulk int, workloads []string, roles ...string) AdminActionDecl {
	return AdminActionDecl{Action: manifestAction(procedure, bulk, roles...), Workloads: workloads}
}

// shaped is the shape's record of an action: its manifest entry with the
// declared roles and bulk bound cleared (the effective ones replace them).
func shaped(procedure, workload string, bulk int, roles ...string) ShapeAdminAction {
	a := manifestAction(procedure, 0)
	a.RequestSchema, a.ResponseSchema = canonicalRawJSON(a.RequestSchema), canonicalRawJSON(a.ResponseSchema)
	return ShapeAdminAction{Action: a, Workload: workload, Roles: roles, BulkMaxRows: bulk}
}

func adminManifest() *AdminActionsManifest {
	return &AdminActionsManifest{Digest: digest("e"), Actions: []AdminActionDecl{
		decl("/acme.orders.v1.OrderService/RefundOrder", 500, []string{"api"}, "support", "billing"),
		decl("/acme.orders.v1.OrderService/ResendReceipt", 0, []string{"api"}, "support"),
		decl("/acme.users.v1.UserService/DeleteUser", 0, []string{"users"}, "support"),
	}}
}

// Absence is the off switch: a disabled declaration is dropped from the
// canonical shape, so an env that never enables admin actions encodes and
// hashes exactly as it did before the field.
func TestAdminActionsDisabledIsTheAbsenceOfOne(t *testing.T) {
	base := Shape{Kind: EnvSelfManaged, Objects: []ShapeObject{obj("Deployment", "api", "a")}}
	disabled := base
	disabled.AdminActions = &ShapeAdminActions{Port: DefaultAdminPort, Roles: map[string]ShapeAdminRole{"support": {Members: []string{"ana@acme.test"}}}}
	want, _ := json.Marshal(base.Canonical())
	got, _ := json.Marshal(disabled.Canonical())
	if string(got) != string(want) {
		t.Errorf("a disabled declaration changed the shape:\n got %s\nwant %s", got, want)
	}
	if strings.Contains(string(got), "admin_actions") {
		t.Errorf("the shape names admin_actions: %s", got)
	}
	if r, err := ResolveAdminActions(disabled.AdminActions, nil, adminManifest()); r != nil || err != nil {
		t.Errorf("ResolveAdminActions(disabled) = %+v, %v; want nil", r, err)
	}
}

// An enabled declaration round-trips through the canonical encoding, its
// lists sorted, and validates.
func TestAdminActionsCanonicalRoundTrip(t *testing.T) {
	p := adminPolicy()
	p.Roles = map[string]ShapeAdminRole{"support": {Members: []string{"bo@acme.test", "ana@acme.test"}}, "billing": {OrgRoles: []string{"owner", "admin"}}}
	p.Approvals = &ShapeApprovals{Mode: DeliveryEnforce, Required: 1, Approvers: []string{"bo@acme.test"}, Expires: DefaultApprovalExpiry}
	p.ManifestDigest = digest("e")
	p.Actions = []ShapeAdminAction{
		{Action: manifestAction("/acme.users.v1.UserService/DeleteUser", 7, "declared"), Workload: "users", Roles: []string{"support"}},
		{Action: manifestAction("/acme.orders.v1.OrderService/RefundOrder", 0), Workload: "api", Roles: []string{"support", "billing"}, BulkMaxRows: 10},
	}
	s := Shape{Kind: EnvSelfManaged, Objects: []ShapeObject{obj("Deployment", "api", "a")}, AdminActions: p}.Canonical()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	a := s.AdminActions
	if got := a.Roles["support"].Members; !reflect.DeepEqual(got, []string{"ana@acme.test", "bo@acme.test"}) {
		t.Errorf("members not sorted: %v", got)
	}
	if a.Actions[0].Procedure != "/acme.orders.v1.OrderService/RefundOrder" || !reflect.DeepEqual(a.Actions[0].Roles, []string{"billing", "support"}) {
		t.Errorf("actions not sorted by procedure, roles sorted: %+v", a.Actions)
	}
	if a.Approvals.Expires != "" {
		t.Errorf("the default expiry survived canonical: %q", a.Approvals.Expires)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back Shape
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Canonical(), s) {
		t.Errorf("round trip changed the declaration:\n got %+v\nwant %+v", back.AdminActions, s.AdminActions)
	}
	// No manifest yet: still an array, never null.
	empty, _ := json.Marshal(Shape{AdminActions: adminPolicy()}.Canonical().AdminActions)
	if !strings.Contains(string(empty), `"actions":[]`) {
		t.Errorf("an empty actions list encodes as %s, want []", empty)
	}
}

func TestResolveAdminActions(t *testing.T) {
	ten, zero := 10, 0
	t.Run("no manifest records the policy with no actions", func(t *testing.T) {
		got, err := ResolveAdminActions(adminPolicy(), map[string]AdminActionPolicy{"Nope.Nothing": {Enabled: false}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got == nil || len(got.Actions) != 0 || got.Actions == nil || got.ManifestDigest != "" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("overrides join the manifest", func(t *testing.T) {
		p := adminPolicy()
		p.BulkMaxRows = 50
		approvals := &ShapeApprovals{Mode: DeliveryEnforce, Required: 1, Approvers: []string{}}
		got, err := ResolveAdminActions(p, map[string]AdminActionPolicy{
			"OrderService.RefundOrder":                  {Enabled: true, Roles: []string{"billing"}, BulkMaxRows: &ten},
			"acme.users.v1.UserService/DeleteUser":      {Enabled: false},
			"acme.orders.v1.OrderService/ResendReceipt": {Enabled: true, Approvals: approvals, BulkMaxRows: &zero},
		}, adminManifest())
		if err != nil {
			t.Fatal(err)
		}
		resend := shaped("/acme.orders.v1.OrderService/ResendReceipt", "api", 0, "support")
		resend.Approvals = approvals
		deleteUser := shaped("/acme.users.v1.UserService/DeleteUser", "users", 0, "support")
		deleteUser.Disabled = true
		want := []ShapeAdminAction{shaped("/acme.orders.v1.OrderService/RefundOrder", "api", 10, "billing"), resend, deleteUser}
		if !reflect.DeepEqual(got.Actions, want) {
			t.Errorf("actions:\n got %+v\nwant %+v", got.Actions, want)
		}
		if got.ManifestDigest != digest("e") {
			t.Errorf("digest %q", got.ManifestDigest)
		}
		if err := (Shape{AdminActions: got}).AdminActions.validate(); err != nil {
			t.Errorf("the resolved declaration does not validate: %v", err)
		}
		if a, _ := got.Action("/acme.orders.v1.OrderService/ResendReceipt"); !reflect.DeepEqual(got.ApprovalsFor(a), approvals) {
			t.Errorf("an action's own approvals do not replace the env's")
		}
	})
	t.Run("a dangerous action is never bulk", func(t *testing.T) {
		d := decl("/a.v1.S/M", 50, []string{"api"}, "support")
		d.Dangerous, d.Confirm = true, adminaction.ConfirmTyped
		got, err := ResolveAdminActions(adminPolicy(), nil, &AdminActionsManifest{Digest: digest("e"), Actions: []AdminActionDecl{d}})
		if err != nil || got.Actions[0].BulkMaxRows != 0 {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	t.Run("bulk is the least of the proto, the env and the hard cap", func(t *testing.T) {
		m := &AdminActionsManifest{Digest: digest("e"), Actions: []AdminActionDecl{decl("/a.v1.S/M", 5000, []string{"api"}, "support")}}
		p := adminPolicy()
		p.BulkMaxRows = MaxAdminBulkMaxRows
		got, err := ResolveAdminActions(p, nil, m)
		if err != nil || got.Actions[0].BulkMaxRows != MaxAdminBulkMaxRows {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	for name, tc := range map[string]struct {
		key, want string
		manifest  *AdminActionsManifest
	}{
		"an override naming no action": {key: "OrderService.Refund", want: "no admin action this release declares"},
		"a short key matching two packages": {key: "OrderService.RefundOrder", want: "spell it as pkg.Service/Method", manifest: &AdminActionsManifest{Digest: digest("e"), Actions: []AdminActionDecl{
			decl("/acme.orders.v1.OrderService/RefundOrder", 0, []string{"api"}, "support"),
			decl("/acme.orders.v2.OrderService/RefundOrder", 0, []string{"api"}, "support"),
		}}},
		"an override in a project declaring no action": {key: "OrderService.RefundOrder", want: "no admin action this release declares", manifest: &AdminActionsManifest{}},
	} {
		t.Run(name, func(t *testing.T) {
			m := tc.manifest
			if m == nil {
				m = adminManifest()
			}
			_, err := ResolveAdminActions(adminPolicy(), map[string]AdminActionPolicy{tc.key: {Enabled: false}}, m)
			if err == nil || !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("two keys naming one action", func(t *testing.T) {
		_, err := ResolveAdminActions(adminPolicy(), map[string]AdminActionPolicy{
			"OrderService.RefundOrder":                {Enabled: false},
			"acme.orders.v1.OrderService/RefundOrder": {Enabled: true},
		}, adminManifest())
		if err == nil || !strings.Contains(err.Error(), "twice") {
			t.Fatalf("err = %v", err)
		}
	})
}

// A shape written by another producer is held to forge.AdminActions' checks.
func TestAdminActionsValidate(t *testing.T) {
	action := func(mut func(*ShapeAdminAction)) func(*ShapeAdminActions) {
		return func(a *ShapeAdminActions) {
			act := shaped("/acme.orders.v1.OrderService/RefundOrder", "api", 0, "support")
			mut(&act)
			a.Actions, a.ManifestDigest = []ShapeAdminAction{act}, digest("e")
		}
	}
	for name, tc := range map[string]struct {
		mut  func(*ShapeAdminActions)
		want string
	}{
		"a privileged port":      {func(a *ShapeAdminActions) { a.Port = 443 }, "port 443"},
		"no rate":                {func(a *ShapeAdminActions) { a.RatePerMinute = 0 }, "rate_per_minute 0"},
		"bulk over the hard cap": {func(a *ShapeAdminActions) { a.BulkMaxRows = 1001 }, "bulk_max_rows 1001"},
		"key generation 0":       {func(a *ShapeAdminActions) { a.KeyGeneration = 0 }, "key_generation 0"},
		"a role not lower_snake": {func(a *ShapeAdminActions) { a.Roles = map[string]ShapeAdminRole{"Support": {}} }, `role "Support" is not lower_snake`},
		"an unknown org role": {func(a *ShapeAdminActions) {
			a.Roles = map[string]ShapeAdminRole{"support": {OrgRoles: []string{"support"}}}
		}, `org role "support"`},
		"a member with a space": {func(a *ShapeAdminActions) {
			a.Roles = map[string]ShapeAdminRole{"support": {Members: []string{"ana smith"}}}
		}, "member"},
		"a member named twice": {func(a *ShapeAdminActions) {
			a.Roles = map[string]ShapeAdminRole{"support": {Members: []string{"a@x", "a@x"}}}
		}, "twice"},
		"audited approvals":       {func(a *ShapeAdminActions) { a.Approvals = &ShapeApprovals{Mode: DeliveryAudit, Required: 1} }, "always enforce"},
		"approvals naming nobody": {func(a *ShapeAdminActions) { a.Approvals = &ShapeApprovals{Mode: DeliveryEnforce, Required: 2} }, "no approvers"},
		"approvals bad role": {func(a *ShapeAdminActions) {
			a.Approvals = &ShapeApprovals{Mode: DeliveryEnforce, Required: 1, ApproverRoles: []string{"member"}}
		}, "approver_roles"},
		"a bad digest":             {func(a *ShapeAdminActions) { a.ManifestDigest = "md5:x" }, "manifest_digest"},
		"actions without a digest": {func(a *ShapeAdminActions) { action(func(*ShapeAdminAction) {})(a); a.ManifestDigest = "" }, "no manifest_digest"},
		"a bad procedure":          {action(func(x *ShapeAdminAction) { x.Procedure = "OrderService.RefundOrder" }), "is not a procedure"},
		"no workload":              {action(func(x *ShapeAdminAction) { x.Workload = "" }), "names no workload"},
		"dangerous in bulk":        {action(func(x *ShapeAdminAction) { x.Dangerous, x.Confirm, x.BulkMaxRows = true, adminaction.ConfirmTyped, 5 }), "never run in bulk"},
		"a stale schema digest":    {action(func(x *ShapeAdminAction) { x.SchemaDigest = digest("f") }), "schema_digest"},
		"an unknown confirm":       {action(func(x *ShapeAdminAction) { x.Confirm = "double" }), "not a valid manifest entry"},
		"an id not the procedure":  {action(func(x *ShapeAdminAction) { x.ID = "acme.orders.v1.OrderService.Refund" }), "not a valid manifest entry"},
		"no roles":                 {action(func(x *ShapeAdminAction) { x.Roles = nil }), "names no role"},
		"an action role bad":       {action(func(x *ShapeAdminAction) { x.Roles = []string{"Billing"} }), `role "Billing"`},
		"bulk over the env's":      {action(func(x *ShapeAdminAction) { x.BulkMaxRows = 101 }), "bulk_max_rows 101"},
		"audited action approvals": {action(func(x *ShapeAdminAction) { x.Approvals = &ShapeApprovals{Mode: DeliveryAudit, Required: 1} }), "always enforce"},
		"an action twice": {func(a *ShapeAdminActions) {
			action(func(*ShapeAdminAction) {})(a)
			a.Actions = append(a.Actions, a.Actions[0])
		}, "recorded twice"},
	} {
		t.Run(name, func(t *testing.T) {
			a := adminPolicy()
			tc.mut(a)
			err := Shape{AdminActions: a}.Validate()
			if err == nil || !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "admin_actions") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want a refusal naming %q", err, tc.want)
			}
		})
	}
	ok := adminPolicy()
	action(func(*ShapeAdminAction) {})(ok)
	ok.Roles = map[string]ShapeAdminRole{"support": {Members: []string{"ana@acme.test"}, OrgRoles: []string{"admin"}}}
	ok.Approvals = &ShapeApprovals{Mode: DeliveryEnforce, Required: 1, ApproverRoles: []string{"admin"}, RequesterCounts: new(bool)}
	if err := (Shape{AdminActions: ok}).Validate(); err != nil {
		t.Errorf("a valid declaration is refused: %v", err)
	}
}

// The operator-key Secret exists only beside enabled admin actions.
func TestAdminJWKSSecretNeedsAdminActions(t *testing.T) {
	secret := ShapeControlPlaneSecret{Name: AdminJWKSSecretName, Namespace: "app", Cluster: "ctx", ConnectedCluster: "c", Kind: ControlPlaneSecretAdminJWKS, Keys: []string{AdminJWKSKey}}
	s := Shape{ControlPlaneSecrets: []ShapeControlPlaneSecret{secret}}
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "enables admin_actions") {
		t.Fatalf("an admin_jwks secret without admin actions: %v", err)
	}
	s.AdminActions = adminPolicy()
	if err := s.Validate(); err != nil {
		t.Fatalf("an admin_jwks secret beside admin actions: %v", err)
	}
}

// A ConfigMap delivery is for the public operator keys alone, and only a
// control plane that writes one is sent it: one that would write a Secret
// instead leaves the app with no keys.
func TestAdminJWKSConfigMapDelivery(t *testing.T) {
	secret := ShapeControlPlaneSecret{Name: AdminJWKSSecretName, Namespace: "app", Cluster: "ctx", ConnectedCluster: "c", Kind: ControlPlaneSecretAdminJWKS, Object: ControlPlaneSecretObjectConfigMap}
	s := Shape{AdminActions: adminPolicy(), ControlPlaneSecrets: []ShapeControlPlaneSecret{secret}}
	if err := s.Validate(); err != nil {
		t.Fatalf("an admin_jwks ConfigMap: %v", err)
	}
	older := append(BundleDocFeatures(), CapabilityServesAdminActions, CapabilityDeliversAdminKeys)
	err := (&BundleReader{Features: older}).CheckAdminActions(s)
	if err == nil || !strings.Contains(err.Error(), CapabilityDeliversAdminKeysConfigMap) || !strings.Contains(err.Error(), "keys_object") {
		t.Fatalf("a control plane that writes Secrets only: %v", err)
	}
	if err := (&BundleReader{Features: append(older, CapabilityDeliversAdminKeysConfigMap)}).CheckAdminActions(s); err != nil {
		t.Fatalf("a control plane that writes the ConfigMap: %v", err)
	}
	undecoded := &BundleReader{Features: []string{BundleFeatureAdminActions}}
	if got := undecoded.LimitShape(s).ControlPlaneSecrets; len(got) != 0 {
		t.Fatalf("a reader that does not decode the object is sent %+v, which it would write as a Secret", got)
	}

	bad := s
	bad.ControlPlaneSecrets = []ShapeControlPlaneSecret{secret}
	bad.ControlPlaneSecrets[0].Object = "volume"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "object") {
		t.Fatalf("an unknown object: %v", err)
	}
	bad.ControlPlaneSecrets[0] = ShapeControlPlaneSecret{Name: "otel", Namespace: "app", Cluster: "ctx", ConnectedCluster: "c", Kind: ControlPlaneSecretTelemetryToken, Object: ControlPlaneSecretObjectConfigMap}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "ConfigMap is delivered") {
		t.Fatalf("a credential as a ConfigMap: %v", err)
	}
}

// THE SAFETY PROPERTY. Admin actions enabled on a control plane that does
// not serve them, or does not deliver their keys, would be recorded as on
// while nobody could run one: refused, naming what is missing, never
// stripped. Decoding the shape alone (a pin bump) is not serving it.
func TestCheckAdminActions(t *testing.T) {
	enabled := Shape{AdminActions: adminPolicy()}
	all := append(BundleDocFeatures(), CapabilityServesAdminActions, CapabilityDeliversAdminKeys)
	for name, tc := range map[string]struct {
		features []string
		missing  []string
	}{
		"predates it":                      {nil, []string{BundleFeatureAdminActions, CapabilityServesAdminActions, CapabilityDeliversAdminKeys}},
		"a pin bump: every decode feature": {BundleDocFeatures(), []string{CapabilityServesAdminActions, CapabilityDeliversAdminKeys}},
		"keys but no invoke":               {append(BundleDocFeatures(), CapabilityDeliversAdminKeys), []string{CapabilityServesAdminActions}},
		"invoke but no keys":               {append(BundleDocFeatures(), CapabilityServesAdminActions), []string{CapabilityDeliversAdminKeys}},
	} {
		t.Run(name, func(t *testing.T) {
			err := (&BundleReader{Features: tc.features}).CheckAdminActions(enabled)
			if err == nil {
				t.Fatal("enabled admin actions were not refused")
			}
			for _, m := range tc.missing {
				if !strings.Contains(err.Error(), m) {
					t.Errorf("refusal %q does not name %s", err, m)
				}
			}
		})
	}
	if err := (&BundleReader{Features: all}).CheckAdminActions(enabled); err != nil {
		t.Errorf("a control plane that serves them: %v", err)
	}
	if err := (&BundleReader{}).CheckAdminActions(Shape{}); err != nil {
		t.Errorf("no declaration: %v", err)
	}
	if err := (*BundleReader)(nil).CheckAdminActions(enabled); err != nil {
		t.Errorf("the nil reader: %v", err)
	}
}

// A reader that does not decode admin actions is sent the shape without them
// and without the operator-key Secret; one that does keeps both.
func TestLimitShapeAdminActions(t *testing.T) {
	jwks := ShapeControlPlaneSecret{Name: AdminJWKSSecretName, Namespace: "app", Cluster: "ctx", ConnectedCluster: "c", Kind: ControlPlaneSecretAdminJWKS}
	telemetry := ShapeControlPlaneSecret{Name: "otel", Namespace: "app", Cluster: "ctx", ConnectedCluster: "c", Kind: ControlPlaneSecretTelemetryToken}
	s := Shape{AdminActions: adminPolicy(), ControlPlaneSecrets: []ShapeControlPlaneSecret{telemetry, jwks}}
	limited := (&BundleReader{}).LimitShape(s)
	if limited.AdminActions != nil || len(limited.ControlPlaneSecrets) != 1 || limited.ControlPlaneSecrets[0].Kind != ControlPlaneSecretTelemetryToken {
		t.Errorf("a reader that predates admin actions got %+v / %+v", limited.AdminActions, limited.ControlPlaneSecrets)
	}
	if len(s.ControlPlaneSecrets) != 2 {
		t.Errorf("LimitShape mutated its input")
	}
	kept := (&BundleReader{Features: []string{BundleFeatureAdminActions}}).LimitShape(s)
	if kept.AdminActions == nil || len(kept.ControlPlaneSecrets) != 2 {
		t.Errorf("a reader that decodes admin actions lost them: %+v / %+v", kept.AdminActions, kept.ControlPlaneSecrets)
	}
	if !s.HasOptionalParts() {
		t.Errorf("a shape with admin actions reports no optional parts")
	}
}

// Each recorded action carries its whole manifest entry, flat beside the
// env's policy, so the control plane renders, checks and calls it from the
// shape alone; the declared roles and bulk bound give way to the effective
// ones under the same names. A schema with <, > and & survives the shape's
// encoding with its digest intact.
func TestShapeAdminActionCarriesItsManifestEntry(t *testing.T) {
	ten := 10
	got, err := ResolveAdminActions(adminPolicy(), map[string]AdminActionPolicy{
		"OrderService.RefundOrder": {Enabled: true, Roles: []string{"billing"}, BulkMaxRows: &ten},
	}, adminManifest())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(Shape{Kind: EnvSelfManaged, Objects: []ShapeObject{obj("Deployment", "api", "a")}, AdminActions: got}.Canonical())
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		AdminActions struct {
			Actions []map[string]json.RawMessage `json:"actions"`
		} `json:"admin_actions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	refund := doc.AdminActions.Actions[0]
	for _, key := range []string{
		"id", "procedure", "service", "method", "audience", "label", "help", "subject", "fields",
		"confirm", "reason", "idempotent", "impersonate", "dangerous", "user_callable", "dry_run", "mutating",
		"request_schema", "response_schema", "schema_digest",
		"workload", "roles", "bulk_max_rows",
	} {
		if _, ok := refund[key]; !ok {
			t.Errorf("a recorded action has no %q: %s", key, raw)
		}
	}
	if string(refund["roles"]) != `["billing"]` || string(refund["bulk_max_rows"]) != "10" || string(refund["workload"]) != `"api"` {
		t.Errorf("roles %s, bulk_max_rows %s, workload %s: want the env's effective values", refund["roles"], refund["bulk_max_rows"], refund["workload"])
	}
	if !strings.Contains(string(refund["response_schema"]), adminaction.RedactKeyword) || !strings.Contains(string(refund["fields"]), `"from_row":"id"`) {
		t.Errorf("the redacted response field or the form options were lost: %s / %s", refund["response_schema"], refund["fields"])
	}

	var back Shape
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if err := back.Validate(); err != nil {
		t.Fatalf("a decoded shape does not validate (its schema digest broke?): %v", err)
	}
	if !reflect.DeepEqual(back.Canonical().AdminActions, got) {
		t.Errorf("round trip changed the actions:\n got %+v\nwant %+v", back.Canonical().AdminActions.Actions, got.Actions)
	}
	if a, ok := back.AdminActions.Action("/acme.orders.v1.OrderService/RefundOrder"); !ok || a.Label != "RefundOrder" || a.Workload != "api" || !a.DryRun || !a.Mutating {
		t.Errorf("Action = %+v, %v", a, ok)
	}
}

// An enabled action must be served by exactly one of the env's workloads; a
// disabled one by any number.
func TestResolveAdminActionsWorkload(t *testing.T) {
	const proc = "/acme.orders.v1.OrderService/RefundOrder"
	for name, tc := range map[string]struct {
		workloads []string
		disabled  bool
		want      string
		err       string
	}{
		"one":                  {workloads: []string{"api"}, want: "api"},
		"none":                 {err: "is served by no workload of this env"},
		"two":                  {workloads: []string{"api", "api-canary"}, err: "is served by 2 workloads (api, api-canary)"},
		"disabled, none":       {disabled: true},
		"disabled, two":        {workloads: []string{"api", "api-canary"}, disabled: true},
		"disabled, one serves": {workloads: []string{"api"}, disabled: true, want: "api"},
	} {
		t.Run(name, func(t *testing.T) {
			m := &AdminActionsManifest{Digest: digest("e"), Actions: []AdminActionDecl{decl(proc, 0, tc.workloads, "support")}}
			var overrides map[string]AdminActionPolicy
			if tc.disabled {
				overrides = map[string]AdminActionPolicy{"OrderService.RefundOrder": {Enabled: false}}
			}
			got, err := ResolveAdminActions(adminPolicy(), overrides, m)
			if tc.err != "" {
				if err == nil || !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.err) || !strings.Contains(err.Error(), proc) ||
					!strings.Contains(err.Error(), `"acme.orders.v1.OrderService/RefundOrder" = forge.AdminActionPolicy {enabled = False}`) {
					t.Fatalf("err = %v, want a refusal naming %s, %q and the override that disables it", err, proc, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Actions[0].Workload != tc.want || got.Actions[0].Disabled != tc.disabled {
				t.Fatalf("action = %+v, want workload %q", got.Actions[0], tc.want)
			}
			if err := (Shape{AdminActions: got}).Validate(); err != nil {
				t.Errorf("the resolved declaration does not validate: %v", err)
			}
		})
	}
}
