# Next.js server rendering on Reliant Cloud

**Status:** proposed, 2026-12-14. Owner decision in section 5.
**Related:** `frontend/serving` skill (`output: static | standalone |
server`), `deploy/hosting` ("The browser reaches the API on the site's own
origin"), control-plane sites origin and `internal/proxy/deploy_serve.go`.

## Where we are

The public docs say Reliant Cloud "hosts frontends as static exports only,
with no server-side rendering". That is half true:

- **Static export** (`output: static`, the scaffold default) is a hosted
  _site_: files behind the CDN, `/_api` on the same origin, free tier.
- **A Next.js server** (`output: standalone`) already runs on Reliant Cloud as
  a hosted _workload_ from its Dockerfile, like any container. What it does
  not get is the site's shape: it has its own hostname, no CDN in front of its
  hashed assets, and no `/_api` on its origin, so the sign-in cookie and the
  browser's API calls need extra work (a Next.js rewrite to the API's
  `forge.WorkloadURL`, and forwarding cookies on server-side fetches).

So "no SSR" is really "no SSR with the site's guarantees".

## Who needs it

- **Existing Next.js apps** (the largest pool of teams we want to bring in)
  that use server components with request-time data, middleware, server
  actions or route handlers. Asking them to convert to a static export is a
  rewrite, and the adoption strategy is "no rewrite".
- **SEO on dynamic pages** (public profiles, listings, marketplaces). A
  static export can pre-render known pages at build time but not pages
  created after the deploy.

A dashboard behind sign-in does not need SSR; static plus the API is simpler,
cheaper and faster, and stays our default.

## Options

| Option                                                                                                              | Work                                                                                                                                                                                                                                        | What the user gets                                                                     | Verdict                                                                                                                                    |
| ------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| **A. Document and scaffold the standalone workload path**                                                           | Small: a guide, a scaffold flag that writes the rewrite for `/_api` to the API and cookie forwarding for server fetches, a lint that catches a standalone frontend bound as a site                                                          | SSR on Reliant today, own hostname, no CDN for assets                                  | **Do now.** Unblocks adoption immediately                                                                                                  |
| **B. A site with a server**                                                                                         | Medium (control plane): the site's host routes `/_api/*` to the API (as today), hashed assets and `public/` files to the CDN bucket, and every other path to the frontend's workload. One origin, one cookie, CDN for assets, SSR for pages | The Vercel shape on Reliant, with the release, telemetry and gates forge already gives | **Do when the first customer needs SSR on a custom domain**, or as part of the adoption push. The routing table already exists for `/_api` |
| **C. Full Vercel parity** (ISR across replicas, edge middleware, image optimization at the edge, per-route caching) | Large                                                                                                                                                                                                                                       | Feature parity with a company whose whole product is this                              | **No.** Keep the split: a Next.js app that needs this stays on Vercel and calls a forge API on Reliant. Say so plainly                     |

### Option B in more detail

`forge.Frontend { output = "standalone" }` bound `_hosted_frontend(...)`
becomes legal and renders two things from one declaration: a static release
(the build's `.next/static` and `public/`, content-hashed, served by the CDN
exactly as a static site is) and a workload running `node server.js`. The
site's host routes:

| Path                                             | Goes to                                                                           |
| ------------------------------------------------ | --------------------------------------------------------------------------------- |
| `/_api/*`, `/_api/@<name>/*`                     | the API workload (unchanged)                                                      |
| `/_next/static/*`, files that exist in `public/` | the CDN and bucket (cached a year, hashed)                                        |
| everything else                                  | the frontend workload (never cached by the CDN unless the response says `public`) |

ISR and the data cache stay per-replica (Next's default file cache) and are
documented as such; a shared cache handler can come later. The frontend
workload is billed like any service, so a free static site stays free, and an
SSR site needs Reliant Cloud billing. `forge lint --static-export` keeps
telling a static site what it cannot do, and now names `output: standalone`
as the fix.

## 5. Owner decisions

1. Do option A now (recommended).
2. Do option B as part of the existing-apps push, before the first Next.js
   customer migrates (recommended), or wait for a request.
3. Stop saying "no server-side rendering" in the docs as soon as A ships;
   say "server rendering runs as a workload" instead.
