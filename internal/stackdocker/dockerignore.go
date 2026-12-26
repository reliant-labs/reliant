package stackdocker

import "strings"

// dockerignore is the ignore file for the unit's build context: version
// control, secrets, local environments, build output and deploy files never
// belong in an image (and keep a host's native node_modules out).
func dockerignore(id string, in *input) []byte {
	lines := []string{
		"# Maintained by forge. Edit it freely once it is in your repository.",
		"",
		"# Version control and forge's own state",
		".git",
		".gitignore",
		".forge",
		"",
		"# Secrets and local configuration",
		".env",
		".env.*",
		"!.env.example",
		"*.pem",
		"*.key",
		"",
		"# Deploy files and local tooling",
		"deploy/",
		"secrets/",
		".reliant",
		".github",
		".vscode",
		".idea",
		".DS_Store",
		"Dockerfile",
		"Dockerfile.*",
		"*.dockerignore",
		"docker-compose*.yml",
		"docker-compose*.yaml",
		"",
	}
	switch id {
	case "nextjs", "remix", "sveltekit", "nuxt", "astro", "node":
		lines = append(lines, "# JavaScript: dependencies and build output are produced in the image",
			"node_modules", ".next", ".nuxt", ".output", ".svelte-kit", ".turbo", ".cache", "build", "dist", "coverage", "npm-debug.log*", "")
		if id == "node" {
			// A plain service may keep its sources under build/ or dist/.
			lines = removeLines(lines, "build", "dist")
		}
	case "django", "fastapi", "flask", "python":
		lines = append(lines, "# Python: environments and caches are produced in the image",
			"__pycache__", "*.py[cod]", ".venv", "venv", "env/", ".pytest_cache", ".mypy_cache", ".ruff_cache", "*.egg-info", "build", "dist", ".tox", "db.sqlite3", "")
	case "rails", "ruby":
		lines = append(lines, "# Ruby: gems, logs and local data are produced or created in the image",
			"vendor/bundle", ".bundle", "log/*", "tmp/*", "storage/*", "public/assets", "public/packs", "node_modules", "db/*.sqlite3", "db/*.sqlite3-*", "coverage", "")
	case "go":
		lines = append(lines, "# Go: build output and test artifacts",
			"bin/", "*.exe", "*.test", "*.out", "coverage*", "")
	case "rust":
		lines = append(lines, "# Rust: build output",
			"target/", "")
	}
	return []byte(strings.Join(lines, "\n"))
}

func removeLines(lines []string, drop ...string) []string {
	out := lines[:0:0]
	for _, l := range lines {
		skip := false
		for _, d := range drop {
			if l == d {
				skip = true
			}
		}
		if !skip {
			out = append(out, l)
		}
	}
	return out
}
