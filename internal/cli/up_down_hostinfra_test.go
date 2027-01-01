package cli

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/hostinfra"
)

// TestEnvDownStopsHostInfraStartedWithARenderOption: `env up -D` can move a
// HostInfra data_dir, and `env down` renders without the option, so it looked
// for the server in another directory and left it listening.
func TestEnvDownStopsHostInfraStartedWithARenderOption(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL and runs a real postgres; runs in task test")
	}
	port := freePort(t)
	state := t.TempDir()
	dir := workloadURLProject(t, "dev", `    project = "acme"
    env = "dev"
    infra = [forge.HostInfra {name = "postgres", port = `+strconv.Itoa(port)+`, database = "acme", data_dir = option("state") or ".forge/hostinfra/postgres"}]`)
	t.Chdir(dir)
	listening := func() bool {
		conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			_ = conn.Close()
		}
		return err == nil
	}
	t.Cleanup(func() {
		_, _ = hostinfra.StopReport(dir, hostinfra.Spec{Name: "postgres", Engine: "postgres", Port: port, DataDir: state})
	})

	// What `env up -D state=<dir>` does for its infrastructure.
	setRenderOptions([]string{`state="` + state + `"`})
	t.Cleanup(func() { setRenderOptions(nil) })
	entities, err := RenderKCL(t.Context(), dir, "dev")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	groups, err := buildDeployGroups("dev", entities, "")
	if err != nil {
		t.Fatal(err)
	}
	up := func() {
		t.Helper()
		if err := deployInfraGroups(t.Context(), groups, map[string]deploytarget.Provider{
			"host-infra": deploytarget.HostInfraProvider{ProjectDir: dir},
		}); err != nil {
			t.Fatalf("start the host infrastructure: %v", err)
		}
	}
	captureStdout(t, up)
	// A second up finds it running and must not forget that it started it.
	captureStdout(t, up)
	if !listening() {
		t.Fatal("postgres is not listening after the start")
	}

	setRenderOptions(nil)
	var stopped int
	out := captureStdout(t, func() { stopped, err = stopHostInfra("dev") })
	if err != nil || stopped != 1 {
		t.Fatalf("stopHostInfra = %d, %v; want 1 server stopped\n%s", stopped, err, out)
	}
	if listening() {
		t.Fatalf("postgres still listens on :%d after env down\n%s", port, out)
	}
	if !strings.Contains(out, state) {
		t.Errorf("env down does not name the data directory it stopped:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(state, "data", "PG_VERSION")); err != nil {
		t.Errorf("env down did not preserve the data: %v", err)
	}
	if again, err := stopHostInfra("dev"); again != 0 || err != nil {
		t.Errorf("a second env down claims %d stopped, %v", again, err)
	}
}
