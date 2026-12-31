package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

// rrHostsProject is a checkout of github.com/acme/shop with the directories
// the build contexts below name.
func rrHostsProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for rel, body := range map[string]string{
		"go.mod":                     "module github.com/acme/shop\n\ngo 1.24\n",
		"cmd/shop/main.go":           "package main\n",
		"tools/registry/go.mod":      "module github.com/acme/shop/tools/registry\n",
		"tools/gateway/go.mod":       "module github.com/acme/shop/tools/gateway\n\nrequire github.com/acme/shop v1.0.0\n",
		"frontends/web/go.mod":       "module github.com/acme/shop/frontends/web\n",
		"frontends/web/Dockerfile":   "FROM node\n",
		"frontends/ssr/package.json": "{}\n",
		"services/node/package.json": "{}\n",
		"deploy/image/Dockerfile":    "FROM scratch\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Which services could run this module's handlers. A wrong "no" lets a removal
// pass while the service that answers it is silent, so whatever the
// declaration and the checkout do not rule out, could.
func TestRPCHostsMayServe(t *testing.T) {
	image := func(ref string) func(*WorkloadEntity) {
		return func(w *WorkloadEntity) { w.Build, w.Spec.Image = BuildConfigEntity{}, ref }
	}
	build := func(b BuildConfigEntity) func(*WorkloadEntity) { return func(w *WorkloadEntity) { w.Build = b } }
	rules := newRPCHostRules(rrHostsProject(t))
	for name, tc := range map[string]struct {
		opt  func(*WorkloadEntity)
		want bool
	}{
		"a GoBuild":                                  {pgoGo("./cmd/shop", nil), true},
		"the project Dockerfile":                     {pgoDocker(DockerBuild{}), true},
		"an image without provenance":                {image("docker.io/library/registry:3"), true},
		"a project image under an unrelated name":    {image("docker.io/operations/api:v1"), true},
		"an image beside the ones forge builds":      {image("reg/sidecar:v1"), true},
		"an image of the module's owner":             {image("ghcr.io/acme/tools:v1"), true},
		"an image named after the project":           {image("quay.io/x/shop-server:v1"), true},
		"a context that is its own Go module":        {pgoDocker(DockerBuild{Dockerfile: "tools/registry/Dockerfile", Context: "tools/registry"}), false},
		"a module that requires this one":            {pgoDocker(DockerBuild{Context: "tools/gateway"}), true},
		"a frontend built from its own directory":    {pgoDocker(DockerBuild{Dockerfile: "frontends/web/Dockerfile", Context: "frontends/web"}), false},
		"a frontend's Dockerfile, root context":      {pgoDocker(DockerBuild{Dockerfile: "frontends/ssr/Dockerfile"}), false},
		"a Node service":                             {pgoDocker(DockerBuild{Context: "services/node"}), false},
		"a context with only a Dockerfile":           {pgoDocker(DockerBuild{Context: "deploy/image"}), true},
		"a context that resolves to the root":        {pgoDocker(DockerBuild{Context: "tools/.."}), true},
		"a context above the project":                {pgoDocker(DockerBuild{Context: ".."}), true},
		"a Node context handed other build contexts": {pgoDocker(DockerBuild{Context: "services/node", BuildContexts: map[string]config.BuildContext{"src": {Path: "."}}}), true},
		"a stack recipe of another language":         {pgoDocker(DockerBuild{Stack: "django"}), false},
		"the Go stack recipe":                        {pgoDocker(DockerBuild{Stack: "go"}), true},
		"another repository's image":                 {pgoDocker(DockerBuild{ContextSource: &config.GitSource{Repo: "https://github.com/acme/other.git", Ref: "main"}}), false},
		"this repository, pinned":                    {pgoDocker(DockerBuild{ContextSource: &config.GitSource{Repo: "git@github.com:Acme/shop", Ref: "main"}}), true},
		"a repository on another host":               {pgoDocker(DockerBuild{ContextSource: &config.GitSource{Repo: "git.acme.dev/shop", Ref: "main"}}), true},
		"a shell command":                            {build(BuildConfigEntity{Type: "shell", Shell: &ShellBuild{Cmd: "make"}}), true},
	} {
		t.Run(name, func(t *testing.T) {
			e := &KCLEntities{Workloads: []WorkloadEntity{clusterWL("api", "x", "ns"), clusterWL("w", "x", "ns", tc.opt)}}
			hosts := rpcHostsOf(e)
			if len(hosts) != 2 || hosts[1].Service != "w" {
				t.Fatalf("hosts = %+v", hosts)
			}
			if got := rules.mayServe(hosts[1], "internal/handlers/item"); got != tc.want {
				t.Errorf("mayServe(%+v) = %v, want %v", hosts[1], got, tc.want)
			}
			// A handler not found in this checkout may be anyone's.
			if !rules.mayServe(hosts[1], "") {
				t.Error("an rpc without a handler here is ruled out")
			}
		})
	}
}

// Whatever stays up may take calls, a worker or an operator too, under the
// name its telemetry has.
func TestRPCHostsOf(t *testing.T) {
	kind := func(name, kind string, opts ...func(*WorkloadEntity)) WorkloadEntity {
		w := clusterWL(name, "x", "ns", opts...)
		w.Kind = kind
		return w
	}
	built := clusterWL("built", "x", "ns")
	built.Runtime = RuntimeEntity{Type: RuntimeBuildOnly}
	hosted := clusterWL("api", "x", "ns")
	hosted.Runtime = RuntimeEntity{Type: RuntimeHosted, Hosted: &HostedRuntime{}}
	got := rpcHostsOf(&KCLEntities{Workloads: []WorkloadEntity{
		kind("worker", "worker", withEnv("OTEL_SERVICE_NAME", "jobs-worker")), kind("controller", "operator", pgoGo("./cmd/ctl/", nil)),
		kind("nightly", "cron"), kind("migrate", "job"), built, hosted,
	}})
	want := []obsbackend.RPCHost{{Service: "jobs-worker"}, {Service: "controller", Main: "cmd/ctl"}, {Service: "api", Hosted: true}}
	for i := range got {
		if i != 1 {
			got[i].Main = "" // the builder's own
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("hosts = %+v\nwant    %+v", got, want)
	}
}

// A binary whose code does not contain the handler is out only when another
// one's does, and one forge could not follow never is.
func TestRPCHostsServers(t *testing.T) {
	hosts := []obsbackend.RPCHost{{Service: "api", Main: "cmd/api"}, {Service: "reporting", Main: "cmd/reporting"},
		{Service: "odd", Main: "cmd/odd"}, {Service: "legacy", Context: "."}}
	rules := newRPCHostRules(rrHostsProject(t))
	rules.reach = map[string]map[string]bool{"cmd/api": {"internal/handlers/item": true}, "cmd/reporting": {}}
	names := func(handlerPkg string) string {
		var out []string
		for _, h := range rules.servers(hosts, handlerPkg) {
			out = append(out, h.Service)
		}
		return strings.Join(out, " ")
	}
	for pkg, want := range map[string]string{
		"internal/handlers/item":  "api odd legacy",
		"internal/handlers/other": "api reporting odd legacy",
		"":                        "api reporting odd legacy",
	} {
		if got := names(pkg); got != want {
			t.Errorf("servers(%q) = %q, want %q", pkg, got, want)
		}
	}
}
