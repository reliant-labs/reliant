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
		"tools/otel/manifest.yaml":   "dist:\n  module: github.com/acme/shop/tools/otel/dist\nprocessors:\n  - gomod: github.com/acme/shop/tools/otel/quota v0.0.0\n",
		"tools/otel/Dockerfile":      "FROM golang\n",
		"tools/otel/.dockerignore":   "_build\n",
		"tools/otel/README.md":       "# github.com/acme/shop\n",
		"tools/otel/quota/go.mod":    "module github.com/acme/shop/tools/otel/quota\n",
		"tools/plugins/quota/go.mod": "module github.com/acme/shop/tools/plugins/quota\n",
		"tools/bindir/quota/go.mod":  "module github.com/acme/shop/tools/bindir/quota\n",
		"tools/bindir/bin/server":    "",
		"tools/output/quota/go.mod":  "module github.com/acme/shop/tools/output/quota\n",
		"tools/output/_build/server": "",
		"tools/hidden/quota/go.mod":  "module github.com/acme/shop/tools/hidden/quota\n",
		"tools/hidden/.bin/server":   "",
		"tools/binary/quota/go.mod":  "module github.com/acme/shop/tools/binary/quota\n",
		"tools/binary/server":        "",
		"tools/loose/quota/go.mod":   "module github.com/acme/shop/tools/loose/quota\n",
		"tools/loose/main.go":        "package main\n",
		"tools/pulls/quota/go.mod":   "module github.com/acme/shop/tools/pulls/quota\n",
		"tools/pulls/builder.yml":    "extensions:\n  - gomod: github.com/acme/shop v1.2.0\n",
		"tools/files/manifest.yaml":  "dist: {}\n",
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
		"a context of separate modules":              {pgoDocker(DockerBuild{Context: "tools/plugins"}), false},
		"separate modules beside a Dockerfile":       {pgoDocker(DockerBuild{Context: "tools/otel"}), true},
		"separate modules and a directory of others": {pgoDocker(DockerBuild{Context: "tools/bindir"}), true},
		"separate modules and build output":          {pgoDocker(DockerBuild{Context: "tools/output"}), true},
		"separate modules and a hidden directory":    {pgoDocker(DockerBuild{Context: "tools/hidden"}), true},
		"separate modules and a loose binary":        {pgoDocker(DockerBuild{Context: "tools/binary"}), true},
		"separate modules and a loose Go file":       {pgoDocker(DockerBuild{Context: "tools/loose"}), true},
		"a manifest that names the project's module": {pgoDocker(DockerBuild{Context: "tools/pulls"}), true},
		"a context with only a manifest":             {pgoDocker(DockerBuild{Context: "tools/files"}), true},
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

// A raw object that runs an image the env builds may serve the project's rpcs,
// whichever kind it is and whichever of its containers runs it. Any other image
// proves nothing, so the object is named instead.
func TestRPCHostsOfRawManifests(t *testing.T) {
	const render = `{
	"workloads": [
		{"name": "api", "kind": "service", "image": "reg/shop", "build": {"type": "go", "cmd": "./cmd/shop"}, "runtime": {"type": "host", "runner": "process"}, "spec": {"kind": "service", "image": "reg/shop:v2"}},
		{"name": "collector", "kind": "tool", "image": "reg/otel", "build": {"type": "docker", "dockerfile": "tools/otel/Dockerfile", "context": "tools/otel"}, "runtime": {"type": "build-only"}, "spec": {"kind": "tool"}},
		{"name": "base", "kind": "tool", "image": "acme/base", "build": {"type": "docker", "context": "deploy/image"}, "runtime": {"type": "build-only"}, "spec": {"kind": "tool"}}
	],
	"helm_charts": [{"name": "redis", "version": "1", "namespace": "x"}],
	"generated": [{"name": "crds"}],
	"manifests": [
		{"kind": "Deployment", "metadata": {"name": "admin"}, "spec": {"template": {"spec": {"containers": [{"image": "reg/shop:v1"}], "initContainers": [{"image": "reg/shop@sha256:1"}]}}}},
		{"kind": "StatefulSet", "metadata": {"name": "named"}, "spec": {"template": {"spec": {"containers": [{"image": "reg/shop", "env": [{"name": "OTEL_SERVICE_NAME", "value": "backoffice"}]}]}}}},
		{"kind": "DaemonSet", "metadata": {"name": "sidecar"}, "spec": {"template": {"spec": {"containers": [{"image": "envoy"}, {"image": "reg/shop"}]}}}},
		{"kind": "Job", "metadata": {"name": "init"}, "spec": {"template": {"spec": {"initContainers": [{"image": "reg/shop"}], "containers": [{"image": "busybox"}]}}}},
		{"kind": "CronJob", "metadata": {"name": "nightly"}, "spec": {"jobTemplate": {"spec": {"template": {"spec": {"containers": [{"image": "docker.io/acme/base:1"}]}}}}}},
		{"kind": "Pod", "metadata": {"name": "api"}, "spec": {"containers": [{"image": "reg/shop"}]}},
		{"kind": "List", "items": [{"kind": "Deployment", "metadata": {"name": "listed"}, "spec": {"template": {"spec": {"containers": [{"image": "reg/shop"}]}}}}]},
		{"kind": "StatefulSet", "metadata": {"name": "gateway"}, "spec": {"template": {"spec": {"containers": [{"image": "reg/otel"}]}}}},
		{"kind": "DaemonSet", "metadata": {"name": "prepull"}, "spec": {"template": {"spec": {"containers": [{"image": "acme/base", "command": ["sleep", "infinity"]}]}}}},
		{"kind": "Deployment", "metadata": {"name": "delayed"}, "spec": {"template": {"spec": {"containers": [{"image": "reg/shop", "command": ["sh", "-c", "sleep 5 && server"]}]}}}},
		{"kind": "Deployment", "metadata": {"name": "temporal"}, "spec": {"template": {"spec": {"containers": [{"image": "temporalio/server:1"}]}}}},
		{"kind": "Deployment", "metadata": {"name": "other"}, "spec": {"template": {"spec": {"containers": [{"image": "quay.io/other/shop"}]}}}},
		{"kind": "ConfigMap", "metadata": {"name": "conf"}, "data": {"containers": "image"}}
	]}`
	e, err := parseKCLEntities([]byte(render))
	if err != nil {
		t.Fatal(err)
	}
	rules := newRPCHostRules(rrHostsProject(t))
	var got []string
	for _, h := range rpcHostsOf(e) {
		if rules.mayServe(h, "internal/handlers/item") {
			got = append(got, h.Service+"="+h.Object+":"+h.Main)
		}
	}
	want := []string{"api=:cmd/shop", "admin=Deployment/admin:cmd/shop", "backoffice=StatefulSet/named:cmd/shop", "sidecar=DaemonSet/sidecar:cmd/shop",
		"init=Job/init:cmd/shop", "nightly=CronJob/nightly:", "Pod/api=Pod/api:cmd/shop", "listed=Deployment/listed:cmd/shop", "gateway=StatefulSet/gateway:", "delayed=Deployment/delayed:cmd/shop"}
	if !slices.Equal(got, want) {
		t.Errorf("hosts = %q\nwant    %q", got, want)
	}
	if got := strings.Join(rpcHostsUnread(e), " "); got != "Deployment/other Deployment/temporal Generated/crds HelmChart/redis" {
		t.Errorf("unread = %s", got)
	}
}
