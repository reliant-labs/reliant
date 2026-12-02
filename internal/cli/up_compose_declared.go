package cli

// Compose services the env binds but the compose file does not define.
//
// docker-compose.yml is scaffolded with the optional services a project
// uses (generator/compose_services.go): MinIO once deploy/kcl declares a
// bucket, the local telemetry stack while the observability feature is on.
// The env files are the project's, and can bind one before the compose file
// carries it — the first bucket declared in dev/main.k — and `docker compose
// up minio` then fails with "no such service", which names neither the cause
// nor the fix. This check runs before anything starts and names both.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	yaml "gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/devstack"
)

// preflightComposeServices runs the two compose checks `forge env up` makes
// before anything starts: every bound service is defined
// (refuseUndeclaredComposeServices), then Docker answers for the ones left
// (degradeWithoutDocker).
func preflightComposeServices(ctx context.Context, e *KCLEntities, projectDir, env string, targets []string, w io.Writer) error {
	if err := refuseUndeclaredComposeServices(e, projectDir, env, targets, w); err != nil {
		return err
	}
	return degradeWithoutDocker(ctx, e, env, targets, w)
}

// composeFileServices reads the service names a compose file defines. ok is
// false when the file cannot be read or parsed, or pulls services in from
// elsewhere (`include`), so its own `services` block is not the whole set:
// then compose itself is the authority, and this check stays out of the way.
func composeFileServices(path string) (services map[string]bool, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var doc struct {
		Include  yaml.Node            `yaml:"include"`
		Services map[string]yaml.Node `yaml:"services"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil || !doc.Include.IsZero() {
		return nil, false
	}
	services = make(map[string]bool, len(doc.Services))
	for name := range doc.Services {
		services[name] = true
	}
	return services, true
}

// refuseUndeclaredComposeServices checks every compose workload in scope
// against the compose file it names. A required one the file does not define
// fails the run, naming the service and the fix; an optional one (local
// observability) is dropped with one warning, like a missing Docker daemon,
// together with the workloads that require it.
func refuseUndeclaredComposeServices(e *KCLEntities, projectDir, env string, targets []string, w io.Writer) error {
	if e == nil {
		return nil
	}
	files := map[string]map[string]bool{} // resolved path -> services, nil when unknown
	var optional []string
	missing := map[string][]string{} // compose file (as declared) -> services
	for _, wl := range e.WorkloadsOn(RuntimeCompose) {
		cm := wl.Runtime.Compose
		if cm == nil || !inTargetSet(targets, wl.Name) {
			continue
		}
		file := cm.File
		if file == "" {
			file = "docker-compose.yml"
		}
		path := file
		if !filepath.IsAbs(path) {
			dir := projectDir
			if cm.Shared {
				dir = devstack.SharedProjectDir(projectDir)
			}
			path = filepath.Join(dir, path)
		}
		services, seen := files[path]
		if !seen {
			if s, ok := composeFileServices(path); ok {
				services = s
			}
			files[path] = services
		}
		svc := composeServiceName(wl)
		if services == nil || services[svc] {
			continue
		}
		if cm.Optional {
			optional = append(optional, wl.Name)
			continue
		}
		missing[file] = append(missing[file], svc)
	}
	if len(missing) > 0 {
		var parts []string
		for file, svcs := range missing {
			parts = append(parts, fmt.Sprintf("%s (in %s)", strings.Join(svcs, ", "), file))
		}
		sort.Strings(parts)
		return cliutil.UserErr(Name()+" env up (compose)",
			fmt.Sprintf("deploy/kcl/%s/main.k binds compose service(s) that the compose file does not define: %s",
				env, strings.Join(parts, "; ")),
			"deploy/kcl/"+env+"/main.k",
			fmt.Sprintf("forge scaffolds docker-compose.yml with the services the project declares (minio for a forge.Bucket, valkey for a forge.KeyValueStore): "+
				"`%[1]s project upgrade --check docker-compose.yml` prints the lines that add them, and `%[1]s project upgrade --force docker-compose.yml` takes the whole file if you never edited it. "+
				"Or bind the dependency to a runtime that needs no compose service (a forge.HostInfra)", Name()))
	}
	if len(optional) == 0 {
		return nil
	}
	sort.Strings(optional)
	dependents, collectorSkipped := dropOptionalCompose(e, optional)
	fmt.Fprintf(w, "\n[up] ⚠ the compose file does not define optional compose service(s) %s — skipping them", strings.Join(optional, ", "))
	if len(dependents) > 0 {
		fmt.Fprintf(w, " (and %s, which need them)", strings.Join(dependents, ", "))
	}
	fmt.Fprintln(w)
	if collectorSkipped {
		fmt.Fprintln(w, "[up]   effect: local telemetry is off for this run; the rest of the stack comes up")
	} else {
		fmt.Fprintln(w, "[up]   effect: those services are not running; the rest of the stack comes up")
	}
	fmt.Fprintf(w, "[up]   to enable: add them to the compose file (`%s project upgrade --check docker-compose.yml` prints the ones forge scaffolds: local telemetry, with the observability feature on)\n", Name())
	fmt.Fprintf(w, "[up]   to silence: drop them from deploy/kcl/%s/main.k (scaffolded envs: `_observability = False`)\n", env)
	return nil
}
