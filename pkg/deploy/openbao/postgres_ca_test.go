package openbao

import (
	"encoding/json"
	"strings"
	"testing"
)

// hostSpec is Postgres storage on a server you run, its password delivered by
// the bootstrap source, so forge composes the DSN.
func hostSpec() Spec {
	s := bootstrapPostgresSpec()
	p := *s.Storage.Postgres
	p.CloudSQLInstance, p.GCPServiceAccount, p.PrivateIP = "", "", false
	p.Host = "pg-rw.db.svc"
	s.Storage.Postgres = &p
	s.CloudSQLProxyImage = ""
	return s
}

func renderedDSNAndServer(t *testing.T, s Spec) (dsn, deployment string) {
	t.Helper()
	objs, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	es := find(t, objs, "ExternalSecret", "openbao-storage")
	dsn = nested(t, es, "spec", "target", "template", "data").(map[string]any)[ConnectionURLKey].(string)
	raw, err := json.Marshal(find(t, objs, "Deployment", "openbao"))
	if err != nil {
		t.Fatal(err)
	}
	return dsn, string(raw)
}

// With no CA a host renders as it always has: encrypted, not verified.
func TestPostgresCA_UnsetIsUnchanged(t *testing.T) {
	dsn, dep := renderedDSNAndServer(t, hostSpec())
	if want := "postgres://openbao:{{ .password | urlquery }}@pg-rw.db.svc:5432/openbao?sslmode=require"; dsn != want {
		t.Errorf("DSN = %q, want %q", dsn, want)
	}
	for _, absent := range []string{"PGSSLMODE", "PGSSLROOTCERT", "pg-ca"} {
		if strings.Contains(dep, absent) {
			t.Errorf("a host with no CA renders %s", absent)
		}
	}
}

func TestPostgresCA_VerifiesTheServer(t *testing.T) {
	for name, tc := range map[string]struct {
		mut    func(*Postgres)
		volume string
	}{
		"configmap": {
			func(p *Postgres) { p.CAConfigMap = "pg-ca-bundle" },
			`"configMap":{"items":[{"key":"ca.crt","path":"ca.crt"}],"name":"pg-ca-bundle"}`,
		},
		// Only the certificate key of a Secret is mounted, never the rest.
		"secret": {
			func(p *Postgres) { p.CASecret, p.CAKey = "pg-ca-keys", "root.pem" },
			`"secret":{"items":[{"key":"root.pem","path":"ca.crt"}],"secretName":"pg-ca-keys"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := hostSpec()
			tc.mut(s.Storage.Postgres)
			dsn, dep := renderedDSNAndServer(t, s)
			want := "postgres://openbao:{{ .password | urlquery }}@pg-rw.db.svc:5432/openbao?sslmode=verify-full&sslrootcert=/openbao/pg-ca/ca.crt"
			if dsn != want {
				t.Errorf("DSN = %q, want %q", dsn, want)
			}
			for _, present := range []string{
				tc.volume,
				`{"name":"PGSSLMODE","value":"verify-full"}`,
				`{"name":"PGSSLROOTCERT","value":"/openbao/pg-ca/ca.crt"}`,
				`{"mountPath":"/openbao/pg-ca","name":"pg-ca","readOnly":true}`,
			} {
				if !strings.Contains(dep, present) {
					t.Errorf("deployment lacks %s:\n%s", present, dep)
				}
			}
		})
	}
}

func TestPostgresCA_Refused(t *testing.T) {
	both := hostSpec()
	both.Storage.Postgres.CAConfigMap, both.Storage.Postgres.CASecret = "a", "b"
	proxied := bootstrapPostgresSpec()
	p := *proxied.Storage.Postgres
	p.CAConfigMap = "a"
	proxied.Storage.Postgres = &p
	for want, s := range map[string]Spec{"not both": both, "certificate of a host": proxied} {
		if _, err := Render(s); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error containing %q, got %v", want, err)
		}
	}
}
