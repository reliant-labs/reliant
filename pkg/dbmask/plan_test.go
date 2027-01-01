package dbmask

import (
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/schemadef"
)

func col(name, decl string, opts ...func(*schemadef.Column)) schemadef.Column {
	c := schemadef.Column{Name: name, DeclType: decl}
	c.Type, c.IsArray, c.TypeKnown = schemadef.MapDeclaredType(decl)
	for _, o := range opts {
		o(&c)
	}
	return c
}

func notNull(c *schemadef.Column)              { c.NotNull = true }
func pk(c *schemadef.Column)                   { c.IsPK, c.NotNull = true, true }
func comment(s string) func(*schemadef.Column) { return func(c *schemadef.Column) { c.Comment = s } }

// shopSchema: users ← orders ← order_items, users ← audit_logs.
func shopSchema() Schema {
	return Schema{Tables: []schemadef.Table{
		{
			Name: "users", Schema: "public", PKCols: []string{"id"},
			Columns: []schemadef.Column{
				col("id", "BIGINT", pk),
				col("email", "TEXT", notNull, comment("forge:pii=email")),
				col("display_name", "VARCHAR", comment("forge:pii=name")),
				col("bio", "TEXT"),
				col("handle", "TEXT", comment("forge:public — shown on the profile URL")),
				col("api_token", "TEXT", comment("forge:secret")),
				col("password_hash", "TEXT", notNull, comment("forge:secret")),
				col("prefs", "JSONB"),
				col("phone", "BIGINT", comment("forge:pii=phone")),
				col("created_at", "TIMESTAMPTZ", notNull),
				col("search", "TEXT", func(c *schemadef.Column) { c.IsGenerated = true }),
			},
			Indexes: []schemadef.Index{{Name: "users_email_key", Columns: []string{"email"}, Unique: true}},
		},
		{
			Name: "orders", Schema: "public", PKCols: []string{"id"},
			Columns: []schemadef.Column{
				col("id", "BIGINT", pk),
				col("user_email", "TEXT", notNull),
				col("note", "TEXT"),
				col("total_cents", "BIGINT", notNull),
				col("created_at", "TIMESTAMPTZ", notNull),
			},
			ForeignKeys: []schemadef.ForeignKey{{Name: "orders_user_email_fkey", Column: "user_email", RefTable: "users", RefColumn: "email"}},
		},
		{
			Name: "order_items", Schema: "public", PKCols: []string{"id"},
			Columns: []schemadef.Column{
				col("id", "BIGINT", pk),
				col("order_id", "BIGINT", notNull),
				col("sku", "TEXT", notNull),
			},
			ForeignKeys: []schemadef.ForeignKey{{Name: "order_items_order_id_fkey", Column: "order_id", RefTable: "orders", RefColumn: "id"}},
		},
		{
			Name: "audit_logs", Schema: "public", PKCols: []string{"id"},
			Columns: []schemadef.Column{
				col("id", "BIGINT", pk),
				col("user_id", "BIGINT"),
				col("message", "TEXT"),
			},
			ForeignKeys: []schemadef.ForeignKey{{Name: "audit_logs_user_id_fkey", Column: "user_id", RefTable: "users", RefColumn: "id"}},
		},
		{
			Name: "products", Schema: "public", PKCols: []string{"sku"}, Comment: "forge:public: the storefront lists every product",
			Columns: []schemadef.Column{
				col("sku", "TEXT", pk),
				col("title", "TEXT", notNull),
				col("supplier_email", "TEXT", comment("forge:pii=email")),
			},
		},
	}}
}

func mustPlan(t *testing.T, s Schema, p Policy) *Plan {
	t.Helper()
	plan, err := NewPlan(s, p)
	if err != nil {
		t.Fatalf("NewPlan: %v", err)
	}
	return plan
}

func planned(t *testing.T, plan *Plan, table, column string) ColumnPlan {
	t.Helper()
	tp, ok := plan.Table(table)
	if !ok {
		t.Fatalf("no table %s in the plan", table)
	}
	c, ok := tp.Column(column)
	if !ok {
		t.Fatalf("no column %s.%s in the plan", table, column)
	}
	return c
}

func TestNewPlan_ClassifiesEveryColumn(t *testing.T) {
	plan := mustPlan(t, shopSchema(), Policy{Tables: map[string]TablePolicy{
		"users": {Columns: map[string]Strategy{"bio": StrategyRedact}},
	}})
	for _, tc := range []struct {
		table, column string
		strategy      Strategy
		by            Classification
	}{
		{"users", "id", StrategyKeep, ByKey},
		{"users", "email", StrategyEmail, ByMarker},
		{"users", "display_name", StrategyName, ByMarker},
		{"users", "bio", StrategyRedact, ByPolicy},
		{"users", "handle", StrategyKeep, ByMarker},
		{"users", "api_token", StrategyNull, BySecret},
		{"users", "password_hash", StrategyHash, BySecret}, // NOT NULL: hashed, never kept
		{"users", "prefs", StrategyJSONRedact, ByUnclassified},
		{"users", "phone", StrategyHash, ByMarker}, // a phone kept as a number
		{"users", "created_at", StrategyKeep, ByType},
		{"orders", "user_email", StrategyEmail, ByForeignKey}, // written as users.email
		{"orders", "note", StrategyText, ByUnclassified},
		{"orders", "total_cents", StrategyKeep, ByType},
		{"order_items", "order_id", StrategyKeep, ByKey},
		{"order_items", "sku", StrategyText, ByUnclassified},
		{"products", "title", StrategyKeep, ByTablePublic},
		{"products", "supplier_email", StrategyEmail, ByMarker}, // a marker beats the table's forge:public
	} {
		c := planned(t, plan, tc.table, tc.column)
		if c.Strategy != tc.strategy || c.ClassifiedBy != tc.by {
			t.Errorf("%s.%s = %s by %s, want %s by %s", tc.table, tc.column, c.Strategy, c.ClassifiedBy, tc.strategy, tc.by)
		}
	}
	users, _ := plan.Table("users")
	if len(users.Generated) != 1 || users.Generated[0] != "search" {
		t.Errorf("generated columns = %v, want [search]", users.Generated)
	}
	if _, ok := users.Column("search"); ok {
		t.Error("a generated column is not written")
	}
	if !planned(t, plan, "users", "email").Unique {
		t.Error("users.email is in a unique index")
	}
	// Load order: a table after the tables it references.
	pos := map[string]int{}
	for i, tp := range plan.Tables {
		pos[tp.Name] = i
	}
	if pos["users"] > pos["orders"] || pos["orders"] > pos["order_items"] || pos["users"] > pos["audit_logs"] {
		t.Errorf("load order %v puts a table before one it references", plan.Tables)
	}
}

func TestNewPlan_UnclassifiedRule(t *testing.T) {
	copyPlan := mustPlan(t, shopSchema(), Policy{Unclassified: UnclassifiedCopy})
	if c := planned(t, copyPlan, "orders", "note"); c.Strategy != StrategyKeep || c.ClassifiedBy != ByUnclassified {
		t.Errorf("under copy, orders.note = %s by %s", c.Strategy, c.ClassifiedBy)
	}
	if c := planned(t, copyPlan, "users", "email"); c.Strategy != StrategyEmail {
		t.Errorf("copy only touches unclassified columns; users.email = %s", c.Strategy)
	}

	_, err := NewPlan(shopSchema(), Policy{Unclassified: UnclassifiedRefuse})
	var pe *PlanError
	if !errors.As(err, &pe) {
		t.Fatalf("refuse with unclassified columns: err = %v, want a *PlanError", err)
	}
	for _, want := range []string{"users.bio (text) is unclassified", "orders.note", "order_items.sku", "audit_logs.message", "users.prefs"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal missing %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "users.email") || strings.Contains(err.Error(), "products.title") {
		t.Errorf("a classified column was refused:\n%v", err)
	}
}

func TestNewPlan_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		policy Policy
		want   string
	}{
		"unknown table":       {Policy{Tables: map[string]TablePolicy{"userz": {}}}, "names table userz"},
		"unknown column":      {Policy{Tables: map[string]TablePolicy{"users": {Columns: map[string]Strategy{"emial": StrategyKeep}}}}, "column users.emial"},
		"keep a secret":       {Policy{Tables: map[string]TablePolicy{"users": {Columns: map[string]Strategy{"api_token": StrategyKeep}}}}, "a forge:secret column"},
		"type mismatch":       {Policy{Tables: map[string]TablePolicy{"users": {Columns: map[string]Strategy{"created_at": StrategyEmail}}}}, "which that type cannot take"},
		"null a NOT NULL":     {Policy{Tables: map[string]TablePolicy{"orders": {Columns: map[string]Strategy{"total_cents": StrategyNull}}}}, "nulls orders.total_cents, which is NOT NULL"},
		"constant on unique":  {Policy{Tables: map[string]TablePolicy{"users": {Columns: map[string]Strategy{"email": StrategyRedact}}}}, "users.email is unique"},
		"reference mismatch":  {Policy{Tables: map[string]TablePolicy{"orders": {Columns: map[string]Strategy{"user_email": StrategyKeep}}}}, "a reference must be written as the column it references"},
		"generated override":  {Policy{Tables: map[string]TablePolicy{"users": {Columns: map[string]Strategy{"search": StrategyKeep}}}}, "a generated column"},
		"none under NOT NULL": {Policy{Tables: map[string]TablePolicy{"orders": {Rows: RowsNone}}}, "orders keeps no rows, but order_items.order_id references it"},
		"unknown strategy":    {Policy{Tables: map[string]TablePolicy{"users": {Columns: map[string]Strategy{"bio": "scramble"}}}}, `strategy "scramble"`},
		"where with none":     {Policy{Tables: map[string]TablePolicy{"users": {Rows: RowsNone, Where: "id > 1"}}}, "rows = none keeps none"},
		"two statements":      {Policy{Tables: map[string]TablePolicy{"users": {Where: "true; drop table users"}}}, "without ';'"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewPlan(shopSchema(), tc.policy)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// Shape-preserving fakes are not safe for credentials, even if they change
// ordinary personal data. Phone leaves alphabetic tokens untouched; JSON
// redaction retains keys and booleans in structured secrets.
func TestNewPlan_SecretOverrides(t *testing.T) {
	masker, err := NewMasker([]byte("secret-override-test-key"))
	if err != nil {
		t.Fatal(err)
	}
	const token = "alphabeticAPIToken"
	got, err := masker.Mask(StrategyPhone, Field{Type: ColumnType{Class: ClassText}}, token)
	if err != nil || got != token {
		t.Fatalf("phone masking alphabetic token = %q, %v; want unchanged token", got, err)
	}
	for _, decl := range []string{"TEXT", "JSON", "JSONB"} {
		for _, strategy := range Strategies {
			t.Run(decl+"/"+string(strategy), func(t *testing.T) {
				schema := Schema{Tables: []schemadef.Table{{
					Schema: "public", Name: "credentials",
					Columns: []schemadef.Column{col("secret", decl, comment("forge:secret"))},
				}}}
				plan, err := NewPlan(schema, Policy{Tables: map[string]TablePolicy{
					"credentials": {Columns: map[string]Strategy{"secret": strategy}},
				}})
				switch strategy {
				case StrategyNull, StrategyHash, StrategyRedact:
					if err != nil {
						t.Fatalf("safe secret override refused: %v", err)
					}
					if c := planned(t, plan, "credentials", "secret"); c.Strategy != strategy || c.ClassifiedBy != ByPolicy {
						t.Fatalf("secret = %s by %s, want %s by policy", c.Strategy, c.ClassifiedBy, strategy)
					}
				default:
					var pe *PlanError
					if plan != nil || !errors.As(err, &pe) || !strings.Contains(err.Error(), "a forge:secret column") {
						t.Fatalf("unsafe secret override: plan = %v, err = %v; want secret refusal", plan, err)
					}
				}
			})
		}
	}
}

// A table that keeps no rows nulls the nullable references into it.
func TestNewPlan_RowsNoneNullsNullableReferences(t *testing.T) {
	s := shopSchema()
	// audit_logs references users through a nullable column; give users no rows
	// and every NOT NULL referrer no rows either.
	plan := mustPlan(t, s, Policy{Tables: map[string]TablePolicy{
		"users":       {Rows: RowsNone},
		"orders":      {Rows: RowsNone},
		"order_items": {Rows: RowsNone},
	}})
	if c := planned(t, plan, "audit_logs", "user_id"); c.Strategy != StrategyNull || c.ClassifiedBy != ByForeignKey {
		t.Errorf("audit_logs.user_id = %s by %s, want null by foreign-key", c.Strategy, c.ClassifiedBy)
	}
	if users, _ := plan.Table("users"); users.Keep != "FALSE" {
		t.Errorf("users.Keep = %q, want FALSE", users.Keep)
	}
}

// A where keeps its own rows and every row a kept row references.
func TestNewPlan_SubsetKeepsReferencedParents(t *testing.T) {
	plan := mustPlan(t, shopSchema(), Policy{Tables: map[string]TablePolicy{
		"orders": {Where: "created_at > now() - interval '90 days'"},
		"users":  {Where: "email LIKE '%@staff.example'"},
	}})
	orders, _ := plan.Table("orders")
	if !strings.HasPrefix(orders.Keep, "(created_at > now() - interval '90 days') OR EXISTS (SELECT 1 FROM \"public\".\"order_items\" AS t1 WHERE t1.\"order_id\" = t0.\"id\")") {
		t.Errorf("orders.Keep = %s", orders.Keep)
	}
	users, _ := plan.Table("users")
	for _, want := range []string{
		"(email LIKE '%@staff.example')",
		// users referenced by orders that are themselves kept by their own where
		// or by their items.
		`EXISTS (SELECT 1 FROM "public"."audit_logs" AS t1 WHERE t1."user_id" = t0."id")`,
		`EXISTS (SELECT 1 FROM "public"."orders" AS t2 WHERE t2."user_email" = t0."email" AND ((created_at > now() - interval '90 days') OR EXISTS (SELECT 1 FROM "public"."order_items" AS t3 WHERE t3."order_id" = t2."id")))`,
	} {
		if !strings.Contains(users.Keep, want) {
			t.Errorf("users.Keep missing %s:\n%s", want, users.Keep)
		}
	}
	if items, _ := plan.Table("order_items"); items.Keep != "" {
		t.Errorf("order_items has no where and keeps every row, got %q", items.Keep)
	}
}

func TestNewPlan_SubsetThroughACycleIsRefused(t *testing.T) {
	s := Schema{Tables: []schemadef.Table{{
		Name: "employees", Schema: "public", PKCols: []string{"id"},
		Columns:     []schemadef.Column{col("id", "BIGINT", pk), col("manager_id", "BIGINT"), col("hired_at", "TIMESTAMPTZ")},
		ForeignKeys: []schemadef.ForeignKey{{Name: "employees_manager_id_fkey", Column: "manager_id", RefTable: "employees", RefColumn: "id"}},
	}}}
	if _, err := NewPlan(s, Policy{}); err != nil {
		t.Fatalf("a self-reference with every row kept plans: %v", err)
	}
	_, err := NewPlan(s, Policy{Tables: map[string]TablePolicy{"employees": {Where: "hired_at > now() - interval '1 year'"}}})
	if err == nil || !strings.Contains(err.Error(), "foreign-key cycle (employees → employees)") {
		t.Fatalf("err = %v, want the cycle named", err)
	}
}

// A schema built without the catalog derives types from the declared type;
// a NOT NULL column of a type masking cannot fake must be classified.
func TestNewPlan_UnfakeableNotNullAsksForAClassification(t *testing.T) {
	s := Schema{Tables: []schemadef.Table{{
		Name: "places", Schema: "public", PKCols: []string{"id"},
		Columns: []schemadef.Column{col("id", "BIGINT", pk), col("location", "POINT", notNull), col("area", "POLYGON"), col("ip", "INET")},
	}}}
	_, err := NewPlan(s, Policy{})
	if err == nil || !strings.Contains(err.Error(), "places.location is NOT NULL of type point") {
		t.Fatalf("err = %v, want places.location named", err)
	}
	plan := mustPlan(t, s, Policy{Tables: map[string]TablePolicy{"places": {Columns: map[string]Strategy{"location": StrategyKeep}}}})
	if c := planned(t, plan, "places", "area"); c.Strategy != StrategyNull {
		t.Errorf("a nullable unfakeable column is nulled, got %s", c.Strategy)
	}
	if c := planned(t, plan, "places", "ip"); c.Strategy != StrategyIP {
		t.Errorf("inet masks with ip by default, got %s", c.Strategy)
	}
}
