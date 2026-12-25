package buildtarget

import (
	"fmt"
	"path/filepath"
	"strings"
)

// DockerContextPathError is why a DockerBuild.context written as a path cannot
// name a directory of the project: it is absolute, or it leaves the project
// root. nil for an unset context and for one inside the project. It reads the
// path only, never the filesystem, so render, lint and build judge it alike.
func DockerContextPathError(projectDir, workload, context string) error {
	context = strings.TrimSpace(context)
	if context == "" {
		return nil
	}
	if isAbsAnywhere(context) {
		return fmt.Errorf(
			"service %q declares build context %q, which is absolute: "+
				"DockerBuild.context is a directory RELATIVE to the project root, so it stays "+
				"valid on another machine and in CI", workload, context)
	}
	root, err := filepath.Abs(projectDir)
	if err != nil {
		return fmt.Errorf("service %q: resolving the project root %q: %w", workload, projectDir, err)
	}
	rel, err := filepath.Rel(root, filepath.Join(root, context))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf(
			"service %q declares build context %q, which escapes the project root: "+
				"DockerBuild.context must name a directory inside the project. "+
				"To build files outside the project, either pin them as the context "+
				"(context = forge.GitSource {repo = \"…\", ref = \"<tag or full commit sha>\"}, "+
				"which may be this repository), or keep a context inside the project and declare a "+
				"NAMED build_contexts entry the Dockerfile COPY --from=s", workload, context)
	}
	return nil
}
