package dbdrill

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// Use a real TLS/SCRAM server: an already-connected pgtest handle cannot
// establish whether the drill enforces channel binding during authentication.
func TestInspectConnection(t *testing.T) {
	testkit.Slow(t, "boots TLS/SCRAM PostgreSQL in Docker")
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("docker is not available")
	}
	// Docker's own work has a limit of its own, so a busy docker does not use
	// up the time of the checks and is not read as a fault of the drill.
	const image, startLimit = "postgres:17-alpine", 5 * time.Minute
	startCtx, cancelStart := context.WithTimeout(context.Background(), startLimit)
	defer cancelStart()
	if err := testhost.PullDockerImage(startCtx, image); err != nil {
		t.Fatalf("docker did not provide the image (limit %s): %v", startLimit, err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"drill-rw.test.svc"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, block := range map[string]*pem.Block{"tls.crt": {Type: "CERTIFICATE", Bytes: der}, "tls.key": {Type: "PRIVATE KEY", Bytes: secret}} {
		if err := os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	name, password := "forge-drill-auth-"+randomHex(6), rand.Text()
	cutOff := false
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		for {
			out, _ := exec.CommandContext(ctx, "docker", "rm", "-fv", name).Output()
			// Docker can still create the container of a run that was cut off.
			if !cutOff || strings.TrimSpace(string(out)) == name || ctx.Err() != nil {
				return
			}
			time.Sleep(time.Second)
		}
	})
	args := append([]string{"run", "-d", "--name", name}, testdocker.Labels("dbdrill-auth")...)
	args = append(args, "-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD="+password, "-e", "POSTGRES_HOST_AUTH_METHOD=scram-sha-256", "-v", dir+":/fixtures:ro", "--entrypoint", "sh", image, "-ec", "cp /fixtures/tls.* /tmp/; chown postgres:postgres /tmp/tls.*; chmod 600 /tmp/tls.key; exec docker-entrypoint.sh postgres -c ssl=on -c ssl_cert_file=/tmp/tls.crt -c ssl_key_file=/tmp/tls.key")
	out, err := exec.CommandContext(startCtx, "docker", args...).CombinedOutput()
	if cutOff = err != nil && startCtx.Err() != nil; cutOff {
		t.Fatalf("docker did not start the container within %s; the drill was not tested: %v\n%s", startLimit, err, out)
	}
	if err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for exec.CommandContext(ctx, "docker", "exec", name, "pg_isready", "-h", "127.0.0.1").Run() != nil {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(100 * time.Millisecond)
	}
	out, err = exec.CommandContext(ctx, "docker", "port", name, "5432/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	address := strings.TrimSpace(string(out))
	d := &Drill{Config: Config{Owner: "postgres", Database: "postgres", Namespace: "test", Cluster: ClusterShape{Name: "drill"}}}
	cfg, err := inspectionConfig(d.Config, password)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "drill-rw.test.svc" || cfg.Port != 5432 {
		t.Fatal("unexpected cluster address")
	}
	// Only transport routing changes. TLS/authentication/session parameters all
	// come from the production builder, as with a Kubernetes port forward.
	cfg.LookupFunc = func(_ context.Context, host string) ([]string, error) {
		return []string{host}, nil
	}
	cfg.DialFunc = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var readOnly string
	if err := conn.QueryRow(ctx, "SHOW default_transaction_read_only").Scan(&readOnly); err != nil || readOnly != "on" {
		t.Fatalf("read-only = %q: %v", readOnly, err)
	}
	if _, err := conn.Exec(ctx, "CREATE TABLE must_not_write(id int)"); err == nil {
		t.Fatal("drill connection allowed a write")
	}
	// Prepare a view whose row exists only in the actual TLS/read-only session.
	admin := cfg.Copy()
	admin.RuntimeParams["default_transaction_read_only"] = "off"
	setup, err := pgx.ConnectConfig(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer setup.Close(context.Background())
	if _, err := setup.Exec(ctx, `CREATE VIEW inspection_session AS SELECT 1 FROM pg_stat_ssl WHERE pid = pg_backend_pid() AND ssl AND current_setting('default_transaction_read_only') = 'on'`); err != nil {
		t.Fatal(err)
	}
	d.Config.Checks.Rows = []RowCheck{{Table: "inspection_session", Min: 1}}
	report := &Report{}
	if err := d.inspectDatabase(ctx, cfg, time.Time{}, report); err != nil {
		t.Fatal(err)
	}
	if len(report.Checks) != 1 || !report.Checks[0].OK {
		t.Fatalf("session check: %+v", report.Checks)
	}
	bad := cfg.Copy()
	bad.Password = "wrong-password"
	if c, err := pgx.ConnectConfig(ctx, bad); err == nil {
		c.Close(ctx)
		t.Fatal("wrong run password accepted")
	} else if !strings.Contains(err.Error(), "password authentication failed") {
		t.Fatalf("unexpected rejection: %v", err)
	}
	// A TLS server that accepts trust authentication cannot prove possession
	// of the run password and must be rejected, even though login would work.
	out, err = exec.CommandContext(ctx, "docker", "exec", "-u", "postgres", name, "sh", "-ec", `printf 'host all all all trust\n' > "$PGDATA/pg_hba.conf"; pg_ctl reload -D "$PGDATA"`).CombinedOutput()
	if err != nil {
		t.Fatalf("reload: %v\n%s", err, out)
	}
	// Wait for reload, observing the rejection rather than a fixed sleep.
	for {
		c, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			if !strings.Contains(err.Error(), "channel binding") {
				t.Fatalf("unexpected rejection: %v", err)
			}
			break
		}
		c.Close(ctx)
		if ctx.Err() != nil {
			t.Fatal("server without channel binding was accepted")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
