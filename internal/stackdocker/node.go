package stackdocker

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// nodeData is what the Node templates render.
type nodeData struct {
	Label       string
	Image       string
	PM          string
	Corepack    bool
	Files       []string
	CopyAll     bool
	CacheTarget string
	Install     string
	Build       string
	Prune       string
	Port        int
	Env         []string
	Standalone  bool
	HasPublic   bool
	OutputOnly  string
	Start       string
}

type nodePackage struct {
	Main            string            `json:"main"`
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	PackageManager  string            `json:"packageManager"`
	Engines         struct {
		Node string `json:"node"`
	} `json:"engines"`
}

var (
	nextStandaloneRE = regexp.MustCompile("\\boutput\\s*:\\s*[^,}\\n]*[\"'`]standalone[\"'`]")
	firstIntRE       = regexp.MustCompile(`\d+`)
	lifecycleScripts = []string{"preinstall", "install", "postinstall", "prepare", "prepublish"}
	devServerRE      = regexp.MustCompile(`\b(dev|preview|serve)\b`)
)

func nodeBuilder(id string) func(*input) (any, error) {
	return func(in *input) (any, error) { return buildNode(in, id) }
}

func buildNode(in *input, id string) (any, error) {
	raw := in.read("package.json")
	if raw == "" {
		return nil, errors.New("no package.json in the build context")
	}
	var pkg nodePackage
	if err := json.Unmarshal([]byte(raw), &pkg); err != nil {
		return nil, fmt.Errorf("package.json does not parse: %w", err)
	}
	pm := in.unit.Build.PackageManager
	if pm == "" || in.exists("bun.lock") || in.exists("bun.lockb") {
		pm = "npm"
		if in.exists("bun.lock") || in.exists("bun.lockb") || strings.HasPrefix(pkg.PackageManager, "bun@") {
			pm = "bun"
		}
	}
	d := &nodeData{
		Label: in.unit.Stack.Framework,
		Image: nodeImage,
		PM:    pm,
		Port:  in.resolvePort(),
	}
	if major, _ := strconv.Atoi(firstIntRE.FindString(pkg.Engines.Node)); major >= 23 {
		d.Image = "node:24-alpine"
		in.assume("package.json engines.node (%q) asks for a newer Node than 22: the image is node:24-alpine", pkg.Engines.Node)
	}

	if err := nodeInstall(in, d, &pkg, pm); err != nil {
		return nil, err
	}

	for _, s := range lifecycleScripts {
		if pkg.Scripts[s] != "" {
			d.CopyAll = true
		}
	}
	for _, deps := range []map[string]string{pkg.Dependencies, pkg.DevDependencies} {
		for _, v := range deps {
			if strings.HasPrefix(v, "file:") || strings.HasPrefix(v, "link:") || strings.HasPrefix(v, "workspace:") || strings.HasPrefix(v, "portal:") {
				d.CopyAll = true
			}
		}
	}

	run := pm + " run "
	defaultBuild := map[string]string{"nextjs": "next build", "sveltekit": "vite build", "nuxt": "nuxt build", "astro": "astro build"}[id]
	switch {
	case pkg.Scripts["build"] != "":
		d.Build = run + "build"
	case defaultBuild != "":
		d.Build = defaultBuild
		in.assume("package.json has no `build` script: the image runs `%s`", defaultBuild)
	case id == "remix":
		return nil, errors.New("package.json has no `build` script, and a Remix app is built by its own (`remix build` or `remix vite:build`, depending on the version): add one")
	}

	if err := nodeStart(in, d, &pkg, id); err != nil {
		return nil, err
	}

	// Only a plain Node service sheds its devDependencies: a framework's
	// runtime may load its config (next.config.ts) or plugins from them.
	if id != "node" || d.Standalone || len(pkg.DevDependencies) == 0 || runsDevDependency(d.Start, pkg.DevDependencies) {
		d.Prune = ""
	}
	return d, nil
}

// startFrom picks the CMD: package.json's start script when useScript, else
// main, else the framework's default (recorded as an assumption).
func startFrom(in *input, script, main, fallback string, useScript bool) string {
	switch {
	case useScript && script != "":
		return plainCmd(script)
	case main != "" && script == "":
		return execForm("node", main)
	default:
		in.assume("start command is the framework's conventional `%s`, read from nothing in package.json", fallback)
		return plainCmd(fallback)
	}
}

// runsDevDependency reports whether the start command names a devDependency
// (tsx, ts-node, nodemon): pruning dev dependencies would break it.
func runsDevDependency(start string, dev map[string]string) bool {
	for name := range dev {
		if strings.Contains(start, name) {
			return true
		}
	}
	return false
}

// nodeInstall fills the install, cache and prune steps for the package
// manager, and the manifest files the install layer copies first.
func nodeInstall(in *input, d *nodeData, pkg *nodePackage, pm string) error {
	files := []string{"package.json"}
	addIfExists := func(rels ...string) {
		for _, r := range rels {
			if in.exists(r) {
				files = append(files, r)
			}
		}
	}
	switch pm {
	case "npm":
		d.CacheTarget = "/root/.npm"
		if lock := in.firstExisting("package-lock.json", "npm-shrinkwrap.json"); lock != "" {
			files = append(files, lock)
			d.Install = "npm ci --no-audit --no-fund"
		} else {
			d.Install = "npm install --no-audit --no-fund"
			in.assume("no package-lock.json: the image runs `npm install`, which resolves dependency ranges at build time (commit a lockfile for reproducible builds)")
		}
		addIfExists(".npmrc")
		d.Prune = "npm prune --omit=dev --ignore-scripts --no-audit --no-fund"
	case "pnpm":
		d.Corepack = true
		d.CacheTarget = "/root/.local/share/pnpm/store"
		if in.exists("pnpm-lock.yaml") {
			files = append(files, "pnpm-lock.yaml")
			d.Install = "pnpm install --frozen-lockfile"
		} else {
			d.Install = "pnpm install --no-frozen-lockfile"
			in.assume("no pnpm-lock.yaml: the image resolves dependency ranges at build time")
		}
		addIfExists("pnpm-workspace.yaml", ".npmrc", "patches")
		d.Prune = "pnpm prune --prod --ignore-scripts"
	case "yarn":
		d.Corepack = true
		berry := in.exists(".yarnrc.yml") || regexp.MustCompile(`^yarn@[2-9]`).MatchString(pkg.PackageManager)
		if berry {
			d.CacheTarget = "/root/.yarn/berry/cache"
			d.Install = "yarn install --immutable"
			addIfExists("yarn.lock", ".yarnrc.yml", ".yarn")
		} else {
			d.CacheTarget = "/usr/local/share/.cache/yarn"
			addIfExists("yarn.lock")
			if in.exists("yarn.lock") {
				d.Install = "yarn install --frozen-lockfile"
			} else {
				d.Install = "yarn install"
				in.assume("no yarn.lock: the image resolves dependency ranges at build time")
			}
			d.Prune = "yarn install --production --frozen-lockfile --ignore-scripts --prefer-offline"
			if !in.exists("yarn.lock") {
				d.Prune = ""
			}
		}
		addIfExists(".npmrc")
	case "bun":
		return errors.New("bun is not supported by forge's Node Dockerfile (no pinned bun image or lockfile install): write a Dockerfile with the oven/bun base, or switch the project to npm, pnpm or yarn")
	default:
		return fmt.Errorf("unknown package manager %q", pm)
	}
	if pm != "npm" && pkg.PackageManager == "" {
		in.assume("package.json has no packageManager field: corepack installs its bundled default %s", pm)
	}
	d.Files = files
	return nil
}

// nodeStart fills the runtime environment and the CMD for the framework.
func nodeStart(in *input, d *nodeData, pkg *nodePackage, id string) error {
	script := pkg.Scripts["start"]
	switch id {
	case "nextjs":
		d.Env = []string{"NEXT_TELEMETRY_DISABLED=1", "HOSTNAME=0.0.0.0"}
		d.HasPublic = in.exists("public")
		if cfg := in.firstExisting("next.config.ts", "next.config.mts", "next.config.mjs", "next.config.js", "next.config.cjs"); cfg != "" && nextStandaloneRE.MatchString(in.read(cfg)) {
			d.Standalone = true
			d.Start = execForm("node", "server.js")
			break
		}
		d.Start = startFrom(in, script, pkg.Main, "next start", !devServerRE.MatchString(script))
	case "remix":
		d.Start = startFrom(in, script, "", "remix-serve ./build/server/index.js", !devServerRE.MatchString(script))
		d.Env = []string{"HOST=0.0.0.0"}
	case "sveltekit":
		d.Env = []string{"HOST=0.0.0.0"}
		d.Start = startFrom(in, script, "", "node build", strings.HasPrefix(script, "node "))
	case "nuxt":
		d.Env = []string{"HOST=0.0.0.0", "NITRO_HOST=0.0.0.0"}
		if strings.HasPrefix(script, "node ") {
			d.Start = startFrom(in, script, "", "", true)
		} else {
			d.Start = startFrom(in, "", "", "node .output/server/index.mjs", false)
			d.OutputOnly = ".output"
		}
	case "astro":
		d.Env = []string{"HOST=0.0.0.0"}
		d.Start = startFrom(in, script, "", "node ./dist/server/entry.mjs", strings.HasPrefix(script, "node "))
		in.assume("the Astro Node adapter is assumed to run in `standalone` mode, which starts its own server from dist/server/entry.mjs")
	default:
		d.Env = []string{"HOST=0.0.0.0"}
		if script == "" && pkg.Main == "" {
			return errors.New("package.json has no `start` script or `main`: there is nothing for the image to run")
		}
		d.Start = startFrom(in, script, pkg.Main, "", script != "")
	}

	return nil
}
