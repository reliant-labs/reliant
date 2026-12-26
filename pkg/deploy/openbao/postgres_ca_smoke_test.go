package openbao

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
)

// Exercise the driver shipped IN OpenBao, not a reimplementation of its TLS
// options. Both the config and PGSSL* environment come from Render. Only the
// Kubernetes Secret delivery and volume projection are replaced by local files.
func TestSmoke_PostgresCA_ServerAuthentication(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: boots OpenBao and TLS PostgreSQL; runs in task test")
	}
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("docker is not available")
	}
	const pgImage = "postgres:17-alpine"
	if err := testhost.PullDockerImage(context.Background(), pgImage); err != nil {
		t.Fatalf("pull PostgreSQL: %v", err)
	}
	s := newSmoke(t)
	// Reuse the smoke certificate issuer, with an independent CA for the
	// negative case. The server certificate covers pg-good, not pg-wrong.
	pgTLS := &smoke{t: t, server: "pg-good", tlsDir: filepath.Join(s.dir, "pg-tls")}
	pgTLS.writeCerts()
	otherTLS := &smoke{t: t, server: "unrelated", tlsDir: filepath.Join(s.dir, "other-tls")}
	otherTLS.writeCerts()
	pgName, pgPassword := s.server+"-pg", rand.Text()
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", pgName).Run() })
	args := append([]string{"run", "-d", "--name", pgName, "--network", s.net,
		"--network-alias", "pg-good", "--network-alias", "pg-wrong"}, testdocker.Labels(smokeDockerOwner)...)
	args = append(args, "-e", "POSTGRES_USER=openbao", "-e", "POSTGRES_PASSWORD="+pgPassword,
		"-e", "POSTGRES_DB=openbao", "-v", pgTLS.tlsDir+":/fixtures:ro",
		"--entrypoint", "sh", pgImage, "-ec",
		// PostgreSQL requires a private server key. Copy the fixture so its
		// ownership can change without touching the host's mounted files.
		"cp /fixtures/tls.* /tmp/; chown postgres:postgres /tmp/tls.*; chmod 600 /tmp/tls.key; exec docker-entrypoint.sh postgres -c ssl=on -c ssl_cert_file=/tmp/tls.crt -c ssl_key_file=/tmp/tls.key")
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("start PostgreSQL: %v\n%s", err, out)
	}
	deadline := time.Now().Add(time.Minute)
	for exec.Command("docker", "exec", pgName, "pg_isready", "-h", "127.0.0.1", "-U", "openbao").Run() != nil {
		if time.Now().After(deadline) {
			logs, _ := exec.Command("docker", "logs", pgName).CombinedOutput()
			t.Fatalf("PostgreSQL not ready:\n%s", logs)
		}
		time.Sleep(300 * time.Millisecond)
	}

	for _, tc := range []struct {
		name, host, options string
		existing, unrelated bool
		denial              string
	}{
		{name: "composed/trusted", host: "pg-good"},
		{name: "composed/unrelated-ca", host: "pg-good", unrelated: true, denial: "unknown authority"},
		{name: "composed/wrong-host", host: "pg-wrong", denial: "pg-wrong"},
		{name: "existing/environment-defaults", host: "pg-good", existing: true},
		{name: "existing/defaults-reject-host", host: "pg-wrong", existing: true, denial: "pg-wrong"},
		{name: "existing/defaults-reject-ca", host: "pg-good", existing: true, unrelated: true, denial: "unknown authority"},
		{name: "existing/verify-full-trusted", host: "pg-good", existing: true, options: "sslmode=verify-full"},
		{name: "existing/require-trusted", host: "pg-good", existing: true, options: "sslmode=require"},
		// Explicit require overrides PGSSLMODE: it checks the chain with
		// PGSSLROOTCERT, but deliberately does not check the hostname.
		{name: "existing/require-ignores-host", host: "pg-wrong", existing: true, options: "sslmode=require"},
		{name: "existing/require-rejects-ca", host: "pg-good", existing: true, options: "sslmode=require", unrelated: true, denial: "unknown authority"},
		{name: "existing/explicit-verify-full", host: "pg-wrong", existing: true, options: "sslmode=verify-full", denial: "pg-wrong"},
		{name: "existing/explicit-root-overrides-env", host: "pg-good", existing: true, options: "sslmode=verify-full&sslrootcert=/other-ca/ca.crt", denial: "unknown authority"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := hostSpec()
			spec.Storage.Postgres.Host = tc.host
			spec.Storage.Postgres.CAConfigMap = "pg-ca"
			if tc.existing {
				spec.Bootstrap = nil // An existing / out-of-band storage Secret.
			}
			objs, err := Render(spec)
			if err != nil {
				t.Fatal(err)
			}
			cfg := find(t, objs, "ConfigMap", "openbao-config").Object["data"].(map[string]any)["config.hcl"].(string)
			cfgPath := filepath.Join(t.TempDir(), "config.hcl")
			mustWrite(t, cfgPath, cfg, 0o644)
			dsn := fmt.Sprintf("postgres://openbao:%s@%s:5432/openbao", pgPassword, tc.host)
			if tc.existing {
				if tc.options != "" {
					dsn += "?" + tc.options
				}
			} else {
				dsn, _ = renderedDSNAndServer(t, spec)
				dsn = strings.ReplaceAll(dsn, "{{ .password | urlquery }}", pgPassword)
			}
			caDir := pgTLS.tlsDir
			if tc.unrelated {
				caDir = otherTLS.tlsDir
			}
			name := s.server + "-client"
			t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", name).Run() })
			args := append([]string{"run", "-d", "--name", name, "--network", s.net}, testdocker.Labels(smokeDockerOwner)...)
			args = append(args, testdocker.Publish(8200)...)
			args = append(args, "--tmpfs", "/openbao/audit:uid=100,gid=1000",
				"-v", s.tlsDir+":/openbao/tls:ro", "-v", cfgPath+":/etc/bao/config.hcl:ro",
				"-v", caDir+":"+postgresCADir+":ro", "-v", otherTLS.tlsDir+":/other-ca:ro",
				"-e", "BAO_STATIC_KEY="+s.hexKey, "-e", "BAO_API_ADDR=https://"+name+":8200",
				"-e", "BAO_CLUSTER_ADDR=https://127.0.0.1:8201", "-e", "BAO_PG_CONNECTION_URL="+dsn)
			for key, value := range containerEnv(find(t, objs, "Deployment", "openbao").Object) {
				if strings.HasPrefix(key, "PGSSL") {
					args = append(args, "-e", key+"="+value)
				}
			}
			args = append(args, smokeOpenBaoImage, "server", "-config=/etc/bao/config.hcl")
			if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
				t.Fatalf("start OpenBao: %v\n%s", err, out)
			}
			deadline := time.Now().Add(30 * time.Second)
			for {
				// OpenBao exits when it refuses the server, and an exited
				// container has no published port: read both in one answer.
				state := inspectClient(t, name)
				if state.running {
					client := &smoke{t: t, ca: s.ca, port: state.port}
					code, _ := client.api("", http.MethodGet, "sys/health?uninitcode=200&sealedcode=200", nil)
					if code == 200 {
						if tc.denial != "" {
							t.Fatal("OpenBao started with an unauthenticated PostgreSQL server")
						}
						// Initialization forces storage writes as well as startup reads.
						code, _ = client.api("", http.MethodPut, "sys/init", map[string]any{"recovery_shares": 1, "recovery_threshold": 1})
						if code != 200 {
							t.Fatalf("initialize OpenBao storage: HTTP %d", code)
						}
						return
					}
				}
				logs, err := exec.Command("docker", "logs", name).CombinedOutput()
				if err != nil {
					t.Fatalf("read OpenBao logs: %v\n%s", err, logs)
				}
				if !state.running {
					// The logs are complete, so the refusal is in them or
					// OpenBao stopped for another reason.
					if tc.denial == "" || state.exitCode == 0 || !strings.Contains(string(logs), "x509:") || !strings.Contains(string(logs), tc.denial) {
						t.Fatalf("OpenBao exited %d without the expected TLS result (denial %q):\n%s", state.exitCode, tc.denial, logs)
					}
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("OpenBao did not reach expected TLS result (denial %q):\n%s", tc.denial, logs)
				}
				time.Sleep(300 * time.Millisecond)
			}
		})
		// Each positive case initializes OpenBao; clear its tables before the
		// next case so successful initialization remains the positive control.
		if out, err := exec.Command("docker", "exec", pgName, "psql", "-U", "openbao", "-c", "DROP SCHEMA public CASCADE; CREATE SCHEMA public;").CombinedOutput(); err != nil {
			t.Fatalf("reset PostgreSQL fixture: %v\n%s", err, out)
		}
	}
}

type clientState struct {
	running  bool
	exitCode int
	port     int // 0 when docker publishes none, as while the container stops
}

func inspectClient(t *testing.T, name string) clientState {
	t.Helper()
	const format = `{{.State.Running}} {{.State.ExitCode}} {{with index .NetworkSettings.Ports "8200/tcp"}}{{(index . 0).HostPort}}{{else}}0{{end}}`
	out, err := exec.Command("docker", "inspect", "-f", format, name).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect OpenBao: %v\n%s", err, out)
	}
	var state clientState
	if _, err := fmt.Sscan(string(out), &state.running, &state.exitCode, &state.port); err != nil {
		t.Fatalf("read OpenBao state %q: %v", out, err)
	}
	return state
}
