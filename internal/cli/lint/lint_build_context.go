// File: internal/cli/lint/lint_build_context.go
//
// docker-build-context — a DockerBuild.context written as a path that
// `forge env build` refuses: absolute, or out of both the project and the git
// repository holding it. A render succeeds, so without this it is found at
// build time. (The rule ID predates contexts elsewhere in the repository being
// allowed, and is kept.) The check is over each env's real render; a render
// that fails here is skipped, since `forge env render` owns render errors.
package lint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"

	"github.com/reliant-labs/forge/internal/buildtarget"
)

const ruleBuildContextOutsideProject = "docker-build-context/outside-project"

func collectBuildContextJSON(rc *lintRunCtx) ([]lintJSONFinding, bool, error) {
	kclDir := deployKCLDirFor(rc.cfg)
	entries, err := os.ReadDir(filepath.Join(rc.cwd, kclDir))
	if err != nil {
		return nil, false, nil
	}
	var out []lintJSONFinding
	gated := false
	for _, e := range entries {
		mainK := filepath.Join(rc.cwd, kclDir, e.Name(), "main.k")
		if _, err := os.Stat(mainK); !e.IsDir() || err != nil {
			continue
		}
		raw, err := lintKCLRun(rc.ctx, rc.cwd, mainK, []string{
			"image_tag=" + strconv.Quote("lint"), "namespace=" + strconv.Quote(""), "env=" + strconv.Quote(e.Name()),
		})
		if err != nil {
			continue
		}
		var render struct {
			Output struct {
				Workloads []struct {
					Name  string `json:"name"`
					Build *struct {
						Type    string          `json:"type"`
						Context json.RawMessage `json:"context"`
					} `json:"build"`
				} `json:"workloads"`
			} `json:"output"`
		}
		if json.Unmarshal(raw, &render) != nil {
			continue
		}
		for _, w := range render.Output.Workloads {
			if w.Build == nil || w.Build.Type != "docker" {
				continue
			}
			// A GitSource context is an object: another tree, not a path here.
			var context string
			if json.Unmarshal(w.Build.Context, &context) != nil {
				continue
			}
			if err := buildtarget.DockerContextPathError(rc.cwd, w.Name, context); err != nil {
				gated = true
				out = append(out, lintJSONFinding{
					File:     kclDir + "/" + e.Name() + "/main.k",
					Severity: lintSevError,
					Rule:     ruleBuildContextOutsideProject,
					Message:  "env " + e.Name() + ": " + err.Error(),
					FixHint:  "pin the context with forge.GitSource, or use a named build_contexts entry",
				})
			}
		}
	}
	return out, gated, nil
}
