---
name: v1.40.0
description: Upgrade Expo apps and shared hooks workspaces to the mobile foundation (Expo SDK 58) and the native dev loop, and fix the web dev-log receiver that let a browser message forge log lines. Adapt owned files; preserve custom configuration.
version: v1.40.0
automation: fix:dev-log-forged-lines, fix:native-portable-runtime-imports, fix:workspace-hooks-lazy-transport, fix:native-input-ref, fix:native-metro-config
detection: grep -qsE '"expo"[[:space:]]*:' frontends/*/package.json && exit 0; test -f packages/hooks/src/transport.ts && exit 0; grep -qsF 'return `[browser:${level}] ${line}`;' frontends/*/src/app/%5F_forge/log/route.ts frontends/*/src/lib/devlog-plugin.ts && exit 0; exit 1
---

# Upgrading to v1.40.0

Mostly mobile changes, plus one security fix every web project gets.

## 0. What `forge project upgrade` does for you

Each of these fixes an owned file whose template changed. Each is a codemod
(`forge fix <name>`, `--dry-run` shows the rewrite; `forge project upgrade` runs them on the
crossing, `forge generate` names a project one has not reached). A codemod rewrites a file
**only when it is byte for byte one an earlier forge wrote**, and to exactly today's template;
an edited file is never touched and is listed with the edit to make, and a file you disowned is
left alone. They are idempotent.

| `forge fix` | the file | what it fixes |
|---|---|---|
| `dev-log-forged-lines` | web: `frontends/<name>/src/app/%5F_forge/log/route.ts` (Next.js), `src/lib/devlog-plugin.ts` (Vite) | **Security, for every web project:** a browser message with a newline can forge `[up]` or `[browser:error]` lines in `.forge/logs`. The receiver now prefixes every line and strips control characters |
| `native-portable-runtime-imports` | Expo: `src/lib/query-client.ts`, `src/hooks/use-*.ts`; workspaces: `packages/hooks/src/use-api-*.ts` | Import the runtime's portable `/interceptors` entry (every published release exports it), not the root barrel, and give mutations `networkMode: "always"` |
| `workspace-hooks-lazy-transport` | `packages/hooks/src/transport.ts`, `tsconfig.json` | A generated service no longer throws at import before the transport is registered; the `WebWorker` lib for `AbortSignal` |
| `native-input-ref` | `packages/ui-native/src/components/input.tsx` | The ref typed from `TextInput`, so one file compiles on React 19 and React Native's strict API |
| `native-metro-config` | `frontends/<name>/metro.config.js` | The `.js` to `.ts` resolver for generated clients and the native dev-log receiver. **Only on Expo SDK 58+** (the file is not valid on SDK 52); on an older SDK it names the resolver block to add by hand |

Not automated, on purpose: **the Expo SDK upgrade** (Expo's own tools own dependency resolution:
`npx expo install --fix`; `forge fix native-expo-sdk-58` only names an app still below SDK 58,
and section 2 is the playbook), and every native **feature** (sign-in, the dev-log forwarder,
query-lifecycle adapters, `expo-dev.cjs`, the config plugin, the Jest harness, `app/_layout`,
`app.json`), which are the project's decision: `forge project rescaffold <path>` writes a missing one.
Sections 1 to 3 below describe each change, for a file a codemod listed or one you edited.

## 1. Native frontend foundation repairs

**Use when** the project has an Expo frontend or a shared hooks workspace package.
These repairs are independent of the Expo SDK version (section 2 covers the SDK
upgrade) and do not add native authentication, signing,
store publication or OTA support. Existing owned code is preserved by generation;
review the following adaptations rather than deleting customized files. Do this
section **before** the SDK upgrade, and in order: the lint and test harness below
needs `tests/setup/expo-fetch.ts` and the Metro resolver before the first
`expo export` or Jest run passes on any SDK.

### Shared workspace transport

`packages/hooks/src/transport.ts` (or the project's named hooks package) is owned
starter code. If its `connectClient` calls `getApiTransport()` while constructing a
client, generated services can fail during import before frontend registration.
Adapt it to use a stable forwarding transport whose methods resolve the registered
transport at RPC invocation:

```ts
const forwardingTransport: Transport = {
  unary: (...args) => getApiTransport().unary(...args),
  stream: (...args) => getApiTransport().stream(...args),
};

export function connectClient<S extends DescService>(service: S) {
  return createClient(service, forwardingTransport);
}
```

Keep existing registration, custom instrumentation and exported APIs. Calls made
before registration still fail explicitly; import alone does not. Swapping the
registered transport affects subsequent calls, not operations already started.
Verify both unary and server-streaming behavior in your consumer before shipping.

### Expo scripts and runtime dependency

New native scaffolds include an owned `expo-dev.cjs` wrapper and `dev` script. The
wrapper forwards Forge's allocated `PORT` as Expo's `--port`; Expo's default CLI
does not consume `PORT` itself. Existing apps should add the wrapper only when absent
(`forge project rescaffold frontends/<name>/expo-dev.cjs`, then set the `dev`
script to `node expo-dev.cjs`), reviewing any custom dev entrypoint. Preserve
`start`, `ios`, `android` and `web` scripts. Do not overwrite custom package scripts.

The native `build` script is an **Expo web static export** into `dist`, not an IPA
or Android package. Add it only if that is the app's declared output (`app.json`
`expo.web.output: "static"`); keep custom
builds and do not mistake a successful Metro/web export for native device evidence.
For the advertised web output, declare `react-dom` directly when absent at the
version your SDK pins (18.3.1 on SDK 52, 19.3.0 on SDK 58; expo lists it only as an
optional peer); review customized existing
versions rather than overwriting them. Reinstall the frontend lockfile.

The old runtime range `^0.2.0` cannot resolve from the observed public registry.
Generation reconciles the dependency with Forge's supported published range;
review the package.json/lockfile diff and reinstall with the project's package
manager. Keep compatible newer custom ranges. These repairs do not change the SDK.

### Native typed public configuration

Regenerate native `src/lib/config_gen.ts`. It now reads explicit statically
addressed `EXPO_PUBLIC_<ENV_VAR>` values so Expo can inline them into the bundle,
using the existing schema defaults and validation. An explicit
`globalThis.__FORGE_CONFIG__` document remains the highest-precedence override.
These values are public, not secret storage; changing them requires a new bundle.
Set them before starting/exporting Expo and restart the bundler when changing the
build environment. Existing browser config.js delivery is unchanged.

Check non-default API/auth/feature values in the same native build. Required-field
errors should name the native build configuration, not a missing browser config.js.
Discovery also recognizes Expo `app.config.ts`/`app.config.js` with package evidence;
existing app.json discovery remains supported.

### Portable runtime imports

The shared helpers import only the runtime's portable `/interceptors` entry, never
the root barrel: the barrel also re-exports the browser dev-log forwarder and DOM
telemetry, and Metro does not tree-shake them out of a native production bundle.
Two edits, in each **Expo** frontend and, in a workspaces project, `packages/hooks` (the
`native-portable-runtime-imports` codemod does both. A web frontend gains nothing from them and
its files are left alone; a project's paths are `frontends/<name>/src/...`, not
`shared/src/...`):

- `src/lib/query-client.ts` and `src/hooks/use-optimistic-mutation.ts` imported
  `userMessage` from the root. Replace it with
  `import { normalizeError } from "@reliantlabs/forge-web-runtime/interceptors"`
  and use `normalizeError(err).message` (the server text without its `[code] `
  prefix) through a local `userFacingMessage` that maps an empty message or
  `"Unknown error"` to "Something went wrong. Please try again.", matching the old
  copy. These two files also carry the mutation `networkMode` default of the
  dev-loop playbook; `forge project upgrade --check <path>` prints each diff.
- `src/hooks/use-api-query.ts`, `use-api-mutation.ts`, `use-join.ts` and
  `use-query-resource.ts` import the `ConnectClientError` **type** from the root;
  move that one import to `@reliantlabs/forge-web-runtime/interceptors`.

`normalizeError` and `ConnectClientError` are exported from `/interceptors` by the
published runtime (checked against 0.13.1 and 0.13.9), so neither edit needs a
runtime upgrade. The runtime source also exports `userMessage` there, but no
published release does and no template imports it.

### Metro must resolve generated clients before the first export

Do this in this section, not at section 3: any screen that imports a generated
client (`*_pb.ts` files import siblings as `./x_pb.js`, from buf's
`import_extension=.js`) fails `expo export` with `Unable to resolve "…_pb.js"`
because Metro does not map `.js` to `.ts`, and that happens on SDK 53 already.
Add the `resolver.resolveRequest` block described in
`forge skill load migrations/v1.40.0/native-dev-loop` (heading "Generated clients
bundle in Metro") to `metro.config.js` first.

### Acceptance for existing apps

Run app and shared-package typechecks and configured tests. Exercise import before
transport registration, subsequent transport replacement, allocated Expo port,
non-default native config, and any advertised static build. Preserve owned edits
across two generations. Actual native auth/streaming/device checks remain separate
foundation gates; these repairs alone do not establish production readiness.

### Native lint and unit-test harness

New Expo scaffolds include owned `eslint.config.cjs`, `jest.config.cjs`,
`tests/setup/expo-fetch.ts`, `tests/fetch-stub.test.ts` and
`tests/app-config.test.ts`. Existing apps may add missing files from the current
scaffold, but must preserve customized lint/test configurations and app config
formats.

**How to get a scaffold file** (this applies everywhere a playbook says "from the
current scaffold"; run it at the project's pinned forge): `forge project rescaffold
<path>...` writes a file that is absent, as forge would scaffold it today (it
refuses a path that exists); `forge project upgrade --check <path>` prints one
existing file's diff against the template; `forge project upgrade --force <path>`
replaces one that exists (use it for a file you never edited). `forge project
upgrade --check --all` lists every file with how far behind it is.

The set belongs together: `jest.config.cjs` lists `tests/setup/expo-fetch.ts` in
`setupFiles` (the `expo/fetch` to `globalThis.fetch` mapping the tests rely on),
so adding the config without that file fails every test suite with `Module
<rootDir>/tests/setup/expo-fetch.ts in the setupFiles option was not found`. Add
both, and `tests/fetch-stub.test.ts` (the pattern for an app test that stubs the
network; it passes on any SDK). `tests/app-config.test.ts` is a Router/identity
configuration smoke test, not native UI, secure-storage or device coverage.
Adapt the file if moving to dynamic Expo config.

This section runs before the SDK upgrade, so install these now (on SDK 52):
React/React DOM 18.3.1, Jest/jest-expo 29/52, `@jest/globals` 29 and the tested
ESLint 9 flat configuration dependency `eslint-config-expo` 9.2.0. Do not assume that package's major implies an Expo SDK
upgrade. Reinstall with the declared package manager and verify `lint`, `typecheck`
and at least one executed test. Native config bounds Jest workers and disables
watching; CLI worker flags may override the defaults for local diagnosis.

Native apps also declare `@babel/runtime: "^7.25.0"` as a direct runtime dependency.
Babel-generated helper imports cannot rely on a transitive/hoisted copy in isolated
pnpm workspaces. Add it when missing and reinstall the workspace lockfile.

These harness files are scaffold-once owned code; generation must not replace
application edits.

On SDK 52, add `"moduleResolution": "bundler"` to the owned native tsconfig's
`compilerOptions` when absent. Its inherited legacy resolver cannot resolve the
runtime's export-map subpaths used by generated hooks (`/service-hooks` and
`/mock-transport`). Review an existing explicit resolver choice rather than
replacing customized settings blindly. Typecheck a real generated service and
bundle with Metro; a no-service starter can miss this failure entirely.

If an existing owned `packages/ui-web/src/index.ts` aliases `ButtonClasses` or
`FormFieldContext` from a default export, replace those two lines with named
re-exports (`export * from "./components/ui/button_classes"` and
`export * from "./components/ui/form_field_context"`). These helpers have no default
export. Fresh workspace barrels now distinguish default components from named-only
helpers; customized existing barrels remain owned and are never overwritten.

Workspace scenario RPC type maps now import protobuf messages from the shared API
package rather than nonexistent app-local `@/gen` modules. Run `forge generate`
and browser/native/shared-package typechecks; do not hand-edit the generated
scenario-rpcs file to repair imports. Standalone import behavior is unchanged.

Jest retains Expo's native transform exceptions and additionally transforms the
runtime/Connect/protobuf ESM modules, including nested pnpm paths. Existing owned
Jest configs need an equivalent narrow allowance to exercise real generated hooks;
config-only smoke tests do not expose this module-loading requirement.

## 2. Expo SDK 52 to 58

**Use when** an Expo frontend's `package.json` declares `expo` below `~58`. New
scaffolds are generated on SDK 58; forge never rewrites an existing app's
`package.json`, `app.json`, `metro.config.js`, `tsconfig.json`, Jest or ESLint
files. Upgrade one SDK at a time with `npx expo install expo@~N.0.0 --fix`, after
section 1 (the foundation, which must be in place first) and before 3.
The per-SDK table, the SDK 56 `expo-doctor` regression, the pnpm `allowBuilds`
entry SDK 58 needs first and the owned files to adapt are in
`forge skill load migrations/v1.40.0/native-sdk`.

## 3. Native dev loop

**Use when** the project has an Expo frontend. New scaffolds include all of it;
existing apps own the affected files and adapt them by hand: the
`babel-preset-expo` dependency, the `expo/fetch` streaming transport and Jest
mapping, the Metro `.js`→`.ts` resolver fallback for generated clients (already
required by section 1), device-reachable API and Metro origins, the Metro port
(delete the mobile `port` line from `deploy/kcl/dev/main.k`), native dev-log
forwarding, the web receivers' `no-control-regex` lint line, focus/connectivity
adapters and the mutation `networkMode` default. Load
`forge skill load migrations/v1.40.0/native-dev-loop`.
