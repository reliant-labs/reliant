---
name: deploy/static-site/adopt
description: Adopt an existing site in place with `forge project new --in-place --kind site` — a Vite SPA or Next.js static export (what it writes, the static-export and Vite port follow-ups, build-time keys), and any other generator (Astro, SvelteKit adapter-static, Nuxt generate, Eleventy, Hugo, Remix/React Router SPA mode, plain HTML) as a `type = "static"` frontend with build_cmd, dev_cmd and public_dir.
---

# Adopt an existing site

The rest of the path (bind it per env, run it, ship it) is `deploy/static-site`;
this is only how an existing site becomes that project without moving a file.

## Vite or Next.js: adopt it where it stands

An existing Vite SPA or Next.js static export (a landing page on Cloudflare
Pages, Netlify, Firebase) becomes a forge project without moving a file:

```bash
cd my-site                                    # the app's root: package.json + vite.config / next.config
reliant forge project new --in-place --kind site --name my-site --dry-run   # every file it would write; writes nothing
reliant forge project new --in-place --kind site --name my-site
```

That writes `forge.yaml` (no `module_path`: a site has no Go module),
`deploy/kcl/kcl.mod` and `deploy/kcl/{dev,staging,prod}/main.k`, each
declaring the root app (`path = "."`, `type = "vite"`, `public_dir = "dist"`
or the literal `build.outDir` it found) bound to its dev server in dev and to
`forge.OnHosted {}` in staging and prod. The app's own files are untouched,
and `.gitignore` is merged. With no go.mod, every Go step (codegen, tidy,
golangci-lint, the contract linter) skips by itself, and the root app is in
the inventory `forge lint` and `forge build` load. A bare `--in-place` over
such a directory stops and names `--kind site` rather than scaffolding a Go
server beside the app.

Because it never edits the app, adoption ends with what the app still needs:

- **Next.js**: it runs the `--static-export` checks and prints each finding
  with file:line. An app that is not yet a static export needs
  `output: "export"` in its `next.config`, and `create-next-app`'s Next 16
  default `cacheComponents: true` must go (`next build` refuses an export with
  it). Make both edits before the first hosted build.
- **Vite**: a stock `vite.config` ignores the `PORT` that `env up` sets, so
  the dev env declares the port Vite really listens on (its literal
  `server.port`, else 5173) instead of a resolved one. To let forge pick a
  free port per checkout, read `process.env.PORT` in `vite.config` and switch
  the dev `port` back to `plugin.resolve_port(...)`; the comment on that line
  shows both.

Build-time keys (`VITE_*`, `NEXT_PUBLIC_*`) become `env_vars` on the frontend
in each env, and are baked in per release; values that must change without a
rebuild belong in `runtime_config`.

## Any other site generator: `type = "static"`

An Astro, SvelteKit (adapter-static), Nuxt (`nuxt generate`), Eleventy, Hugo,
Remix or React Router (SPA mode, `ssr: false`) site, or a folder of HTML, is
adopted the same way. `reliant forge project detect` names what it reads, and
`--kind site` declares it as a `static` frontend:

```kcl
_web_frontend = forge.Frontend {
    name = "web"
    type = "static"
    path = "."
    public_dir = "public"                  # where the build writes the site
    build_cmd = ["hugo", "--minify"]       # unset: `npm run build`; no package.json and unset: no build
    dev_cmd = ["hugo", "server", "--port", str(_web_port)]   # dev env only
}
```

forge runs `build_cmd` in `path` (installing first when there is a
package.json) and publishes `public_dir` through the same hosted, bucket and
Firebase paths as a Vite build. It generates no TypeScript into a static
frontend, sets no `NEXT_PUBLIC_*`/`VITE_*` variable (an `env_vars` entry is
passed exactly as named), and refuses `config` and `telemetry`, which drive
forge's browser SDK. A folder published as it is (`public_dir = "."`) never
ships hidden files (except `.well-known/`), `deploy/`, `secrets/`,
`forge.yaml`, `node_modules/` or an agent's instruction files. Each of these
generators is built by a slow test (`internal/deploytarget`
`TestStaticStacksBuildAndPublish`), which is what `forge project detect`'s
`hosted: true` stands on; the `hugo` binary must be installed wherever the
build runs.
