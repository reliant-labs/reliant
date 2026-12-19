package templates

import (
	"os"
	"path"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

// Unlike the scaffold, forge's owned config must suppress isolated KCL bumps:
// these modules have to move with the CLI and template pins, not on their own.
func TestOwnedDependabotIgnoresKCLUpdates(t *testing.T) {
	body, err := os.ReadFile("../../.github/dependabot.yml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg dependabotConfig
	if err := yaml.Unmarshal(body, &cfg); err != nil {
		t.Fatalf("parse owned Dependabot config: %v", err)
	}

	for _, directory := range []string{"/", "/gen"} {
		t.Run(directory, func(t *testing.T) {
			entries := 0
			for _, update := range cfg.Updates {
				if update.Ecosystem != "gomod" || (update.Directory != directory && !slices.Contains(update.Directories, directory)) {
					continue
				}
				entries++
				ignoresKCL := false
				for _, ignore := range update.Ignore {
					if ignore.DependencyName == "kcl-lang.io/*" && len(ignore.UpdateTypes) == 0 && len(ignore.Versions) == 0 {
						ignoresKCL = true
					}
					// Guard against suppressing unrelated updates with a broad
					// wildcard while fixing the coordinated KCL pins.
					for _, dependency := range []string{"connectrpc.com/connect", "k8s.io/client-go", "go.opentelemetry.io/otel", "golang.org/x/net"} {
						matched, err := path.Match(ignore.DependencyName, dependency)
						if err != nil {
							t.Fatalf("invalid ignore pattern %q: %v", ignore.DependencyName, err)
						}
						if matched || ignore.DependencyName == "*" {
							t.Errorf("ignore %q suppresses unrelated dependency %s", ignore.DependencyName, dependency)
						}
					}
				}
				if !ignoresKCL {
					t.Error("gomod entry must ignore kcl-lang.io/* without update-types or versions restrictions")
				}
			}
			if entries == 0 {
				t.Error("missing gomod update entry")
			}
		})
	}
}
