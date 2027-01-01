package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/opindex"
)

func TestRPCHostsNamespacedCoverage(t *testing.T) {
	e, err := parseKCLEntities([]byte(`{
		"workloads": [{"name": "image", "kind": "tool", "image": "reg/shop", "build": {"type": "go", "cmd": "./cmd/shop"}, "runtime": {"type": "build-only"}, "spec": {"kind": "tool"}}],
		"manifests": [
			{"kind": "Deployment", "metadata": {"name": "api", "namespace": "one"}, "spec": {"template": {"spec": {"containers": [{"image": "reg/shop"}]}}}},
			{"kind": "Deployment", "metadata": {"name": "api", "namespace": "two"}, "spec": {"template": {"spec": {"containers": [{"image": "reg/shop"}]}}}}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	hosts := rpcHostsOf(e)
	if len(hosts) != 2 || hosts[0].Object != "Deployment/one/api" || hosts[1].Object != "Deployment/two/api" || hosts[0].Service == hosts[1].Service {
		t.Fatalf("distinct objects need distinct telemetry candidates: %+v", hosts)
	}
	assertSilentRPCHostBlocksRemoval(t, rrHostsProject(t), hosts)
}

func TestRPCHostsInheritedImageCoverage(t *testing.T) {
	for _, dockerfile := range []string{"Dockerfile", "Dockerfile.server", "server.Dockerfile"} {
		t.Run(dockerfile, func(t *testing.T) {
			root := rrHostsProject(t)
			// The plugin is separate, but the image still runs the project's
			// handlers inherited from the base image's entrypoint.
			p := filepath.Join(root, "tools/plugins", dockerfile)
			if err := os.WriteFile(p, []byte("FROM reg/shop:server\nCOPY quota /plugins/quota\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			e := &KCLEntities{Workloads: []WorkloadEntity{
				clusterWL("api", "x", "ns", pgoGo("./cmd/shop", nil)),
				clusterWL("legacy", "x", "ns", pgoDocker(DockerBuild{Context: "tools/plugins", Dockerfile: "tools/plugins/" + dockerfile})),
			}}
			hosts := rpcHostsOf(e)
			if !newRPCHostRules(root).mayServe(hosts[1], "internal/handlers/todo") {
				t.Fatal("a Dockerfile beside separate modules must remain a candidate")
			}
			assertSilentRPCHostBlocksRemoval(t, root, hosts)
		})
	}
}

func assertSilentRPCHostBlocksRemoval(t *testing.T, root string, hosts []obsbackend.RPCHost) {
	t.Helper()
	deps := rrFacts(func(f *obsbackend.Facts) { f.RPCHosts = hosts }, rrTelemetry(map[string]string{rrDelete: "0", rrOld: "0"}, 14*24*time.Hour))
	out, err := rrRun(t, func() (opindex.RPCDiff, error) { return rrDiff(), nil }, deps, "dev", "--json", "-C", root)
	doc := decode(t, out)
	if exitcode.Of(err) != 2 || doc["verdict"] != "cannot_tell" || doc["reason_code"] != "server_unknown" {
		t.Fatalf("silent candidate must block a pass: err=%v\n%s", err, out)
	}
}
