# Imported hooks in adopted Vite workspaces

An adopted Vite frontend can opt in with its existing package.json
`forge.imported_hooks`. Generated imported hooks stay under the frontend's
`src/hooks/<gen_dir>/` and import that frontend's `@/lib/connect`; project
hooks remain in `packages/hooks`. The frontend must own a regular
`src/lib/connect.ts` exporting a compatible `connectClient` that routes each
service to its intended origin. Forge checks that the file exists, not its
exports or routing: the app owns and must typecheck and test that contract.
Forge never supplies or guesses an origin.

Before writing any imported hooks, Forge checks every planned destination
across the workspace. The connect file and hook destination paths must not
contain symlinks within the project. Forge refuses conflicting destinations,
unstamped files, edited stamps, and paths recorded as scaffold-once. Move the
app's file aside, choose a different `gen_dir`, or disown a previously
generated file to keep it. Excluded files and existing disowned regular files
are left alone; pristine generated files can be refreshed. This check gates
only imported-hook writes: independent shared workspace generation may
already have run. The app still generates its imported protobuf TypeScript
under `src/gen/<gen_dir>/` with its own Buf template.

Forge does not create imported starter tests in adopted Vite workspaces: their
transport and test utilities are app-owned. Existing starter tests, connect,
and test-utils are left alone. Non-workspace starter behavior is unchanged;
other workspace frontend kinds and scaffolded frontends remain unsupported.

Imported keys remain FQN-based. A single QueryClient cannot safely separate
two origins with the same FQN; use separate QueryClients and transport scopes.

## Verification

From the Forge checkout, install Buf, then run:

```sh
(cd web-runtime && npm ci)
go test ./internal/cli -run '^TestImportedWorkspaceRuntime$' -v
```

The fixture invokes the hooks pipeline, including real descriptor extraction,
twice, typechecks both generated production hook files against a typed owned
connect seam, and runs the hooks under Vitest with distinct observable local
transports and a scoped override. It checks ownership and cache keys. It is
not an invocation of the top-level `forge generate` command. That path is
covered separately by `go test -tags=e2e ./internal/cli -run
'^TestE2ENightlyImportedWorkspaceAdoptedVite$' -v` after `npm ci --prefix
web-runtime`. That fixture builds the app-owned imported descriptors with the
lockfile-pinned Buf plugin, invokes `forge generate --no-cache` twice, and
runs strict TypeScript against a consumer of the actual shared and imported
hooks and the app-owned Connect seam. The nightly shard installs the same
lockfile before running this fixture. This is a compile-time check; the
separate runtime test verifies transport and cache behavior.
The runtime test skips only in short mode and runs in the main gate's CLI
lane; gate provisioning installs its lockfile-pinned web-runtime dependencies.
It fails if dependencies are missing. No package installs or remote endpoints
are used during the runtime test.
