package stackdetect

import (
	"slices"
	"sort"
	"strings"
)

// What Reliant Cloud hosts with no configuration, and how that claim is kept
// honest.
//
// A server unit with no Dockerfile builds from the Dockerfile forge maintains
// for its stack (internal/stackdocker renders it; a template build). A unit
// is `hosted` only when its template is in hostedTemplates: a stack whose
// fixture the slow lane builds with `docker build` and then serves over HTTP
// on the port the image declares (internal/stackdocker's
// TestTemplatesBuildAndServe). A stack with a template and no such proof gets
// the template build, `hosted: false`, and a note saying what to check.

// dockerTemplates are the stacks forge maintains a Dockerfile for.
var dockerTemplates = []string{
	"nextjs", "remix", "sveltekit", "nuxt", "astro",
	"node",
	"django", "fastapi", "flask", "python",
	"rails", "ruby",
	"go", "rust",
}

// DockerTemplates lists the stacks forge maintains a Dockerfile for, sorted.
func DockerTemplates() []string {
	out := slices.Clone(dockerTemplates)
	sort.Strings(out)
	return out
}

// HostedTemplates lists the templates the slow lane proves, sorted: a unit
// built from one of them is hosted zero-config.
func HostedTemplates() []string {
	out := make([]string, 0, len(hostedTemplates))
	for id := range hostedTemplates {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// templateBuild makes u a template build of its own directory: forge builds
// the image from the Dockerfile it maintains for template. The build command
// and output the framework uses stay, as what that Dockerfile runs.
func templateBuild(u *Unit, s *scan, template string) {
	u.Build.Kind = BuildTemplate
	u.Build.Context = s.dir
	u.Build.Template = template
	u.Runtime.Kind = RuntimeService
	show := "forge project detect --dockerfile"
	if s.dir != "." {
		show = "forge project detect " + s.dir + " --dockerfile"
	}
	if hostedTemplates[template] {
		u.Runtime.Hosted = true
		u.Runtime.Note = "no Dockerfile: forge builds the image from the Dockerfile it maintains for " + u.Stack.Framework +
			" (`" + show + "` prints it; --write-dockerfile writes it into the repository to edit), and Reliant Cloud runs it on the port it declares"
		return
	}
	u.Runtime.Hosted = false
	u.Runtime.Note = "no Dockerfile: forge has a Dockerfile template for " + u.Stack.Framework +
		" (`" + show + "` prints it), but no test builds and serves one yet, so it is not claimed as hosted: write it with --write-dockerfile, check `docker build` and the port, and deploy that"
}

// staticSite makes u a static site forge builds with command (run in the
// unit's directory; "" for a folder that is already the site) and publishes
// from output: a forge.Frontend of type "static". It is hosted when stack's
// build is proven (hostedStatic).
func staticSite(u *Unit, stack, command, output string) {
	u.Build = Build{Kind: BuildFrontend, FrontendType: StaticFrontendType, Command: command, Output: output}
	u.Runtime = Runtime{Kind: RuntimeStatic}
	decl := StaticFrontendDecl(u.Build)
	if hostedStatic[stack] {
		u.Runtime.Hosted = true
		u.Runtime.Note = "bind " + decl + " to forge.OnHosted and Reliant Cloud hosts the build (`forge project new --in-place --kind site` declares it; forge skill load deploy/static-site)"
		return
	}
	u.Runtime.Note = "forge builds and publishes it as " + decl + ", but no test builds " + u.Stack.Framework +
		" sites through that path yet, so it is not claimed as hosted: declare it, run `forge env deploy` against a staging env and check the site"
}

// StaticFrontendType is the forge.Frontend type of a site generator forge
// has no type of its own for: it runs build_cmd and publishes public_dir.
const StaticFrontendType = "static"

// StaticFrontendDecl is the forge.Frontend declaration a static build
// publishes under: build_cmd only when it is not forge's default
// (`npm run build`), and none for a folder that is the site.
func StaticFrontendDecl(b Build) string {
	decl := `forge.Frontend {type = "static", public_dir = "` + b.Output + `"`
	if argv := BuildArgv(b); len(argv) > 0 && b.Command != npmBuild {
		quoted := make([]string, len(argv))
		for i, a := range argv {
			quoted[i] = `"` + a + `"`
		}
		decl += ", build_cmd = [" + strings.Join(quoted, ", ") + "]"
	}
	return decl + "}"
}

// BuildArgv is the build command as the argv forge runs (no shell: the
// commands the detector suggests are plain words).
func BuildArgv(b Build) []string {
	return strings.Fields(b.Command)
}
