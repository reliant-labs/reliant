package architecture

import (
	"path"
	"strings"
	"testing"
)

// serverGraphFreeCommands are the CLI packages kept apart from the server
// graph, so a command's tests build without the server.
var serverGraphFreeCommands = []string{
	"cmd/reliant/usercmd",
}

// serverGraphPackages are the composition graph and the command tree that
// links it.
var serverGraphPackages = map[string]bool{
	temporalGuardReliantModule + "/internal/app":    true,
	temporalGuardReliantModule + "/cmd/reliant/cmd": true,
}

// TestUserCommandsDoNotLinkTheServerGraph walks what each package and its
// test files import, through this module, and fails on a path to the server
// graph.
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
