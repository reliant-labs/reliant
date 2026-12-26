package deploy

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

func TestRenderManagedDatabaseServer(t *testing.T) {
	connections := int32(100)
	ctx := goldenCtx
	ctx.DatabaseServer = &DatabaseServer{
		Image:          "ghcr.io/cloudnative-pg/postgresql:17.6",
		Resources:      &v1alpha1.Resources{CPURequestMillicores: 2000, MemoryRequestBytes: 7 << 30},
		Locale:         "en_US.UTF8",
		FailoverQuorum: true,
		Parameters:     &PostgresParameters{MaxConnections: &connections, SharedBuffers: "2GB"},
	}
	spec := v1alpha1.ManagedDatabaseSpec{Instances: 3, Synchronous: &v1alpha1.DatabaseSynchronous{}}
	objs, err := RenderManagedDatabase("orders", spec, ctx)
	if err != nil {
		t.Fatal(err)
	}
	cluster := objects(t, objs)["Cluster/orders"]
	for _, c := range []struct {
		path []any
		want any
	}{
		{[]any{"spec", "imageName"}, "ghcr.io/cloudnative-pg/postgresql:17.6"},
		{[]any{"spec", "resources", "requests", "cpu"}, "2"},
		{[]any{"spec", "resources", "limits", "memory"}, "7Gi"},
		{[]any{"spec", "bootstrap", "initdb", "localeCollate"}, "en_US.UTF8"},
		{[]any{"spec", "bootstrap", "initdb", "localeCType"}, "en_US.UTF8"},
		{[]any{"spec", "postgresql", "synchronous", "failoverQuorum"}, true},
		{[]any{"spec", "postgresql", "synchronous", "method"}, "any"},
		{[]any{"spec", "postgresql", "parameters"}, map[string]any{"max_connections": "100", "shared_buffers": "2GB"}},
	} {
		if got := get(cluster, c.path...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v = %#v, want %#v", c.path, got, c.want)
		}
	}
}

// An empty server declaration renders what no declaration renders.
func TestRenderManagedDatabaseEmptyServerChangesNothing(t *testing.T) {
	spec := v1alpha1.ManagedDatabaseSpec{}
	plain, err := RenderManagedDatabase("orders", spec, goldenCtx)
	if err != nil {
		t.Fatal(err)
	}
	ctx := goldenCtx
	ctx.DatabaseServer = &DatabaseServer{Parameters: &PostgresParameters{}}
	declared, err := RenderManagedDatabase("orders", spec, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plain, declared) {
		t.Errorf("an empty DatabaseServer changed the render:\n%v\n%v", plain, declared)
	}
}

func TestRenderManagedDatabaseFailoverQuorumNeedsSynchronous(t *testing.T) {
	ctx := goldenCtx
	ctx.DatabaseServer = &DatabaseServer{FailoverQuorum: true}
	_, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{}, ctx)
	if err == nil || !strings.Contains(err.Error(), "failoverQuorum needs spec.synchronous") {
		t.Fatalf("render = %v, want failoverQuorum refused without spec.synchronous", err)
	}
}

// A declared certificate renders a Certificate for the database's Services and
// points the Cluster's server side at it, leaving the client CA to
// CloudNativePG.
func TestRenderManagedDatabaseCertificate(t *testing.T) {
	ctx := goldenCtx
	ctx.DatabaseServer = &DatabaseServer{Certificate: &DatabaseCertificate{Issuer: "databases-ca"}}
	objs, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := objects(t, objs)
	secret := DatabaseServerCertificateSecret("orders")

	want := map[string]any{"serverTLSSecret": secret, "serverCASecret": secret}
	if got := get(byName["Cluster/orders"], "spec", "certificates"); !reflect.DeepEqual(got, want) {
		t.Errorf("Cluster spec.certificates = %#v, want %#v", got, want)
	}
	certificate, ok := byName["Certificate/"+secret]
	if !ok {
		t.Fatalf("no Certificate/%s", secret)
	}
	for _, c := range []struct {
		path []any
		want any
	}{
		{[]any{"spec", "secretName"}, secret},
		{[]any{"spec", "secretTemplate", "labels"}, map[string]any{"cnpg.io/reload": ""}},
		{[]any{"spec", "usages"}, []any{"server auth"}},
		{[]any{"spec", "issuerRef"}, map[string]any{"group": "cert-manager.io", "kind": "ClusterIssuer", "name": "databases-ca"}},
	} {
		if got := get(certificate, c.path...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v = %#v, want %#v", c.path, got, c.want)
		}
	}
	names, _ := get(certificate, "spec", "dnsNames").([]any)
	for _, service := range []string{"orders-rw", "orders-r", "orders-ro"} {
		host := service + "." + ctx.Namespace + ".svc"
		if !slices.Contains(names, any(host)) {
			t.Errorf("dnsNames %v lack %s", names, host)
		}
	}
}

func TestRenderManagedDatabaseCertificateNeedsAnIssuer(t *testing.T) {
	ctx := goldenCtx
	ctx.DatabaseServer = &DatabaseServer{Certificate: &DatabaseCertificate{}}
	_, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{}, ctx)
	if err == nil || !strings.Contains(err.Error(), "certificate needs an issuer") {
		t.Fatalf("render = %v, want a certificate without an issuer refused", err)
	}
}
