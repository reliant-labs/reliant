package architecture

import (
	"path"
	"strings"
	"testing"
)

// serverGraphFreeCommands are the CLI packages kept apart from the server
// graph, so a command's tests build without the server.
var serverGraphFreeCommands = []string{
	"cmd/reliant/cliconn",
	"cmd/reliant/usercmd",
}

// serverGraphPackages are the packages that bring the server graph, or a large
// part of it, into a test build: the composition graph, the command tree that
// links it, the daemon's runtime, which links about as much alone, and the
// trigger service, which adds about 500 packages (a command takes what it
// needs of triggers from internal/triggers/triggerspec).
var serverGraphPackages = map[string]bool{
	temporalGuardReliantModule + "/internal/app":                    true,
	temporalGuardReliantModule + "/cmd/reliant/cmd":                 true,
	temporalGuardReliantModule + "/internal/toolexec/daemonruntime": true,
	temporalGuardReliantModule + "/internal/triggers":               true,
}

// TestUserCommandsDoNotLinkTheServerGraph walks what each package and its
// test files import, through this module, and fails on a path to one of
// serverGraphPackages.
func TestUserCommandsDoNotLinkTheServerGraph(t *testing.T) {
	t.Parallel()
	repo := root(t)
	for _, pkg := range serverGraphFreeCommands {
		t.Run(pkg, func(t *testing.T) {
			t.Parallel()
			read := sourceImports(t, repo)
			visited := map[string]bool{}
			var queue [][]string
			enqueue := func(chain, imports []string) {
				for _, imp := range imports {
					if isModulePackage(imp) && !visited[imp] {
						visited[imp] = true
						queue = append(queue, append(append([]string(nil), chain...), imp))
					}
				}
			}
			for file, imports := range packageFileImports(t, repo, path.Join(temporalGuardReliantModule, pkg), true) {
				enqueue([]string{file}, imports)
			}
			for len(queue) > 0 {
				chain := queue[0]
				queue = queue[1:]
				last := chain[len(chain)-1]
				if serverGraphPackages[last] {
					t.Errorf("%s links the server graph: %s", pkg, strings.Join(chain, " → "))
					continue
				}
				enqueue(chain, read(last))
			}
		})
	}
}
