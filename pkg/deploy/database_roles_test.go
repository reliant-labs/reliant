package deploy

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// A declared owner is named, with its Secret, in whichever bootstrap the
// database uses; declared roles join the two forge manages.
func TestRenderManagedDatabaseOwnerAndRoles(t *testing.T) {
	limit := int32(5)
	ctx := goldenCtx
	ctx.DatabaseOwner = &DatabaseOwner{Role: "shop", CredentialSecret: "orders-app"}
	ctx.DatabaseRoles = []DatabaseRole{
		{Name: "readers"},
		{Name: "reporting", PasswordSecret: "orders-role-reporting", InRoles: []string{"readers"}, ConnectionLimit: &limit},
	}
	objs, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	cluster := objects(t, objs)["Cluster/orders"]
	if got := get(cluster, "spec", "bootstrap", "initdb", "owner"); got != "shop" {
		t.Errorf("owner = %v, want shop", got)
	}
	if got := get(cluster, "spec", "bootstrap", "initdb", "secret", "name"); got != "orders-app" {
		t.Errorf("owner Secret = %v, want orders-app", got)
	}
	roles, _ := get(cluster, "spec", "managed", "roles").([]any)
	if len(roles) != 4 {
		t.Fatalf("managed roles = %v, want forge_ro, forge_dash and the two declared", roles)
	}
	if get(roles[2], "login") != false || get(roles[2], "disablePassword") != true {
		t.Errorf("a role with no password Secret must not log in: %v", roles[2])
	}
	if get(roles[3], "login") != true || get(roles[3], "passwordSecret", "name") != "orders-role-reporting" {
		t.Errorf("reporting = %v", roles[3])
	}
}

func TestRenderManagedDatabaseOwnerOfARestore(t *testing.T) {
	ctx := backupCtx
	ctx.DatabaseOwner = &DatabaseOwner{Role: "shop", CredentialSecret: "orders-pit-app"}
	spec := v1alpha1.ManagedDatabaseSpec{Restore: &v1alpha1.DatabaseRestore{SourceDatabase: "orders"}}
	objs, err := RenderManagedDatabase("orders-pit", spec, ctx)
	if err != nil {
		t.Fatal(err)
	}
	cluster := objects(t, objs)["Cluster/orders-pit"]
	if get(cluster, "spec", "bootstrap", "recovery", "owner") != "shop" ||
		get(cluster, "spec", "bootstrap", "recovery", "secret", "name") != "orders-pit-app" {
		t.Errorf("recovery = %v", get(cluster, "spec", "bootstrap", "recovery"))
	}
}

func TestRenderManagedDatabaseRefusesReservedAndRepeatedRoles(t *testing.T) {
	for name, roles := range map[string][]DatabaseRole{
		"reserved": {{Name: "forge_ro"}},
		"owner":    {{Name: "orders_app"}},
		"twice":    {{Name: "a"}, {Name: "a"}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := goldenCtx
			ctx.DatabaseRoles = roles
			_, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{}, ctx)
			if err == nil || !strings.Contains(err.Error(), "role ") {
				t.Fatalf("render = %v, want the role refused", err)
			}
		})
	}
}

// The owner cannot take forge's read-only role either.
func TestRenderManagedDatabaseRefusesAReservedOwner(t *testing.T) {
	ctx := goldenCtx
	ctx.DatabaseOwner = &DatabaseOwner{Role: "forge_ro"}
	_, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{}, ctx)
	if err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("render = %v, want the owner refused", err)
	}
}
