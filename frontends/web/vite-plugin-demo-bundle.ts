import fs from "node:fs";
import path from "node:path";
import type { Plugin } from "vite";

/**
 * The forge demo bundle's guard (`vite build --mode demo`, vite.config.ts).
 *
 * demo.reliantlabs.io serves ONLY the forge demo: the console views, the mock
 * transport and its fixtures, the journey engine and "How this app was built".
 * Reliant's chat, onboarding, sign-in, Supabase, daemon and settings code must
 * not be in it: not because the demo would call it (the demo shell's routes
 * never mount it), but because one stray import pulls a whole Reliant subtree
 * into a public bundle that is meant to be small and to reach no backend.
 *
 * So the build itself is the test. At generateBundle every module rollup put
 * in any chunk is checked against RELIANT_ONLY; one match FAILS the build,
 * naming the module and the chunk, and the importer chain is one
 * `vite build --mode demo` + DEMO_BUNDLE_REPORT away. A demo bundle that
 * builds is one with none of them in it.
 *
 * DEMO_BUNDLE_REPORT=<file> also writes every chunk's modules and sizes as
 * JSON (outside the published tree), for size comparisons and for finding
 * who imported what.
 *
 * THE SHELL IS IN THE DEMO GRAPH (since #3519). The demo renders in the app's
 * one shell: the frame (Layout/shell/AppShell.tsx), the nav column and its
 * renderer (Layout/sidebar/ShellNavColumn.tsx, NavRenderer.tsx), the nav
 * config's items (Layout/sidebar/navConfig/items.tsx, with the demo's own
 * config, Forge/Demo/demoNavConfig.ts) and the keyboard host
 * (Shortcuts/ShortcutHost.tsx). They are shared UI, not Reliant-only, so no
 * rule names them. What is app-only comes in through seams the demo leaves
 * empty: the nav body and the Setup Guide (AppShellFrame `nav`, `guide`), the
 * keyboard host's overlays (`overlays`), and Settings' nav sections, which
 * only the app's config imports (navConfig/settings.tsx via hybrid.ts). The
 * rules below are unchanged by it: a shell import that reaches past a seam
 * into a module they name still fails the build, which is the point.
 */

/** A module the demo bundle must not contain, and why. Paths are relative to frontends/web, `/`-separated. */
export interface ReliantOnlyRule {
  /** An exact file (it has an extension), or else a path prefix (`src/components/Chat/`, `src/lib/daemon-`). */
  match: string;
  why: string;
  /** Files under `match` that are plain UI or constants, used by the forge pages too. */
  except?: string[];
}

export const RELIANT_ONLY: readonly ReliantOnlyRule[] = [
  // Sign-in and sessions.
  { match: "node_modules/@supabase/", why: "Supabase sign-in" },
  {
    match: "src/lib/auth/",
    why: "Reliant auth",
    // An import-free constant (the API-key principal's id) the org store compares against.
    except: ["src/lib/auth/apiKeyUser.ts"],
  },
  { match: "src/lib/supabase.ts", why: "Supabase sign-in" },
  { match: "src/components/Auth/", why: "Reliant sign-in screens" },
  { match: "src/components/AuthGuard.tsx", why: "Reliant sign-in" },
  { match: "src/components/AuthInitializer.tsx", why: "Reliant authenticated startup" },
  { match: "src/components/AuthLayout.tsx", why: "Reliant sign-in" },
  { match: "src/components/AuthScreen.tsx", why: "Reliant sign-in" },
  // The app's route tree (both app hosts: Reliant and the forge brand).
  { match: "src/routes.tsx", why: "the app's route tree" },
  { match: "src/settingsSectionRoutes.tsx", why: "Reliant settings" },
  { match: "src/settingsConnectorRoutes.tsx", why: "Reliant settings" },
  { match: "src/workflowsAreaRoutes.tsx", why: "Reliant workflows" },
  { match: "src/components/App.tsx", why: "Reliant's app root" },
  { match: "src/components/Root.tsx", why: "Reliant's app root" },
  // Chat, workflows, the daemon and what runs on it.
  { match: "src/components/Chat/", why: "Reliant chat" },
  { match: "src/components/workflow/", why: "Reliant workflows" },
  { match: "src/components/workflows/", why: "Reliant workflows" },
  { match: "src/components/Automations/", why: "Reliant automations" },
  { match: "src/components/runs/", why: "Reliant runs" },
  { match: "src/components/inbox/", why: "Reliant inbox" },
  { match: "src/components/Machines/", why: "Reliant machines (daemon)" },
  { match: "src/components/MachineDisk/", why: "Reliant machines (daemon)" },
  { match: "src/components/Terminal/", why: "Reliant terminal (daemon)" },
  { match: "src/components/Worktrees/", why: "Reliant worktrees (daemon)" },
  { match: "src/components/FileBrowser/", why: "Reliant files (daemon)" },
  { match: "src/components/Git/", why: "Reliant git (daemon)" },
  { match: "src/components/SourceControl/", why: "Reliant source control (daemon)" },
  { match: "src/components/DaemonWaitState.tsx", why: "Reliant daemon" },
  { match: "src/lib/daemon-wait.ts", why: "Reliant daemon" },
  { match: "src/lib/daemon-retry.ts", why: "Reliant daemon" },
  { match: "src/lib/daemon-resume.ts", why: "Reliant daemon" },
  {
    match: "src/lib/chat",
    why: "Reliant chat",
    // Pure: which page names a chat (the one shell's project scope reads it),
    // and the chat list's project filter as URL/ids.
    except: ["src/lib/chatRoute.ts", "src/lib/chatProjectFilter.ts"],
  },
  { match: "src/store/chat", why: "Reliant chat" },
  { match: "src/store/authStore.ts", why: "Reliant auth" },
  { match: "src/api/authProvider.ts", why: "Reliant auth" },
  // Reliant's onboarding (the journey ENGINE and the forge journey are the demo's; these are not).
  { match: "src/components/OnboardingFlow/", why: "Reliant onboarding" },
  { match: "src/components/Onboarding/OnboardingWizard.tsx", why: "Reliant onboarding" },
  { match: "src/components/Onboarding/OnboardingChecklist.tsx", why: "Reliant onboarding" },
  { match: "src/components/Onboarding/ContextualTip", why: "Reliant onboarding" },
  { match: "src/components/Onboarding/journeys/workflows", why: "Reliant's workflows journey" },
  { match: "src/components/Onboarding/journeys/fixMyPr", why: "Reliant's workflows journey" },
  { match: "src/components/Onboarding/journeys/catalog.ts", why: "Reliant's journeys and end-of-tour hooks" },
  // Settings, billing, orgs, projects: account pages.
  { match: "src/components/Settings/", why: "Reliant settings", except: ["src/components/Settings/providers/accountFormat.ts"] },
  { match: "src/components/Billing/", why: "billing" },
  {
    match: "src/components/Projects/",
    why: "Reliant projects",
    // The one project selector (U7) is the forge console's app switcher too.
    // Its data hooks have demo twins (hooks/project-catalog-queries.demo.ts,
    // hooks/sidebar-project-queries.demo.ts, Apps/startBuilding.demo.ts), so
    // in the demo it lists the demo's apps and reaches no Reliant code.
    except: [
      "src/components/Projects/cloneTargets.ts",
      "src/components/Projects/ProjectSelector.tsx",
      "src/components/Projects/AppChip.tsx",
      "src/components/Projects/ProjectRowSummary.tsx",
      // The console Overview's form for an app with nothing deployed (U6c);
      // its chats are twinned (ProjectChats.demo.tsx).
      "src/components/Projects/NoAppLanding.tsx",
    ],
  },
  { match: "src/components/Claim/", why: "the forge shell's claim flow" },
];

/** The rule `moduleId` breaks, if any. `root` is frontends/web. Virtual and non-file ids never match. */
export function reliantOnlyRule(moduleId: string, root: string, rules: readonly ReliantOnlyRule[] = RELIANT_ONLY): ReliantOnlyRule | undefined {
  const id = moduleId.replace(/^\0/, "").split("?")[0];
  // A demo twin is the demo's own code, wherever it sits.
  if (!path.isAbsolute(id) || /\.demo\.[cm]?[jt]sx?$/.test(id)) return undefined;
  const rel = path.relative(root, id).split(path.sep).join("/");
  // pnpm keeps packages under node_modules/.pnpm/<pkg>@<v>/node_modules/<pkg>/:
  // match on the LAST node_modules segment, which names the package.
  const nm = rel.lastIndexOf("node_modules/");
  const key = nm >= 0 ? rel.slice(nm) : rel;
  return rules.find((r) => (/\.[a-z]+$/.test(r.match) ? key === r.match : key.startsWith(r.match) && !r.except?.includes(key)));
}

/**
 * DEMO TWINS. A module `x.ts` with a sibling `x.demo.ts` is replaced by it in
 * the demo build, for every importer. A twin is the module as the demo needs
 * it (no backend, nobody signed in): lib/connect.demo.ts sends every RPC to the
 * demo's transport, services/controlPlane/config.demo.ts turns the cloud reads
 * on, Forge/Console/consoleHost.demo.ts has no Reliant projects, … A twin
 * exports a subset of its module's names, each typed `typeof Real.<name>`
 * against a type-only import of the module (erased at build, so the twin never
 * imports what it replaces); rollup fails the build when a demo importer needs
 * a name the twin lacks.
 */
export function twinOf(file: string): string | undefined {
  const ext = path.extname(file);
  if (!/^\.[cm]?[jt]sx?$/.test(ext) || file.endsWith(`.demo${ext}`) || file.includes(`${path.sep}node_modules${path.sep}`)) return undefined;
  for (const twinExt of [ext, ".ts", ".tsx"]) {
    const twin = `${file.slice(0, -ext.length)}.demo${twinExt}`;
    if (fs.existsSync(twin)) return twin;
  }
  return undefined;
}

/** The demo build's substitutions: every module with a demo twin is replaced by it. */
export function demoSubstitutes(): Plugin {
  return {
    name: "reliant:demo-substitutes",
    enforce: "pre",
    async resolveId(source, importer, options) {
      if (!importer) return null;
      const resolved = await this.resolve(source, importer, { ...options, skipSelf: true });
      if (!resolved || resolved.external) return resolved;
      const file = resolved.id.split("?")[0];
      const twin = twinOf(file);
      return twin ?? resolved;
    },
  };
}

/**
 * MONACO'S LANGUAGE WORKERS. The demo's one editor is the dashboards'
 * statement editor (Forge/Observability/Dashboards/QueryEditor.tsx: `sql` and
 * `pgsql`), Monarch languages whose models run on Monaco's editor worker. The
 * CSS, HTML, JSON and TypeScript language features stay in the bundle
 * (lib/monacoTheme.ts configures TypeScript's defaults for every editor), but
 * each starts its worker only for a model of its own language, which no demo
 * page creates. So the demo leaves their workers out, about 2 MiB of gzip and
 * most of the demo's total. Vite emits a worker for two spellings, and both
 * become a constructor that throws, saying why:
 *
 *   - lib/monacoBundle.ts's `…/<name>.worker?worker` imports (its
 *     MonacoEnvironment.getWorker): each resolves to a stub module;
 *   - each feature's own factory in its workerManager,
 *     `new Worker(new URL("<name>.worker.js", import.meta.url))`.
 *
 * Monaco's editor worker is untouched. A workerManager that no longer has
 * that factory (a Monaco upgrade) fails the build, rather than quietly
 * shipping the workers again.
 */
export const MONACO_LANGUAGE_WORKER_MANAGER = /\/monaco-editor\/esm\/vs\/languages\/features\/(css|html|json|typescript)\/workerManager\.js$/;

/** lib/monacoBundle.ts's import of a language feature's worker: `monaco-editor/languages/features/<feature>/<name>.worker?worker`. */
export const MONACO_LANGUAGE_WORKER_IMPORT = /^monaco-editor\/languages\/features\/(css|html|json|typescript)\/([\w-]+)\.worker\?worker$/;

const MONACO_WORKER_FACTORY = /new Worker\(\s*new URL\(\s*(["'])([\w.-]+\.worker\.js)\1\s*,\s*import\.meta\.url\s*\)\s*(?:,\s*\{[^{}]*\}\s*)?\)/g;

const NO_WORKER = "\0reliant-demo-no-monaco-worker:";

const noWorkerWhy = (feature: string, worker: string) =>
  `The forge demo ships no Monaco ${feature} language worker (${worker}): its only editor is the dashboards' SQL editor (vite-plugin-demo-bundle.ts).`;

/** `code` (a Monaco language feature's workerManager) with its worker factory throwing; null when it has none. */
export function withoutLanguageWorker(code: string, feature: string): string | null {
  let found = 0;
  const out = code.replace(MONACO_WORKER_FACTORY, (_match, _quote, worker: string) => {
    found++;
    return `(() => { throw new Error(${JSON.stringify(noWorkerWhy(feature, worker))}); })()`;
  });
  return found > 0 ? out : null;
}

/** The module a `?worker` import of a language worker resolves to in the demo: a Worker class that throws. */
export function noWorkerModule(feature: string, worker: string): string {
  return `export default class NoMonacoLanguageWorker { constructor() { throw new Error(${JSON.stringify(noWorkerWhy(feature, `${worker}.worker`))}); } }\n`;
}

export function demoMonacoLanguageWorkers(): Plugin {
  return {
    name: "reliant:demo-monaco-language-workers",
    apply: "build",
    enforce: "pre",
    resolveId(source) {
      const m = MONACO_LANGUAGE_WORKER_IMPORT.exec(source);
      return m ? `${NO_WORKER}${m[1]}/${m[2]}` : null;
    },
    load(id) {
      if (!id.startsWith(NO_WORKER)) return null;
      const [feature, worker] = id.slice(NO_WORKER.length).split("/");
      return noWorkerModule(feature, worker);
    },
    transform(code, id) {
      const feature = MONACO_LANGUAGE_WORKER_MANAGER.exec(id.split("?")[0].split(path.sep).join("/"))?.[1];
      if (!feature) return null;
      const out = withoutLanguageWorker(code, feature);
      if (out === null) {
        this.error(`${id} has no \`new Worker(new URL("….worker.js", import.meta.url))\` to leave out of the forge demo (vite-plugin-demo-bundle.ts MONACO'S LANGUAGE WORKERS): Monaco changed shape; update the pattern.`);
      }
      return { code: out, map: null };
    },
  };
}

export interface DemoBundleReport {
  chunks: { fileName: string; bytes: number; modules: string[] }[];
  assets: { fileName: string; bytes: number }[];
  /** Every module's importers (static and dynamic), to trace how one arrived. */
  importers: Record<string, string[]>;
}

export function demoBundleGuard(): Plugin {
  let root = "";
  return {
    name: "reliant:demo-bundle-guard",
    apply: "build",
    configResolved(config) {
      root = config.root;
    },
    generateBundle(_options, bundle) {
      const rel = (id: string) => path.relative(root, id.replace(/^\0/, "")).split(path.sep).join("/");
      const report: DemoBundleReport = { chunks: [], assets: [], importers: {} };
      for (const id of this.getModuleIds()) {
        const info = this.getModuleInfo(id);
        if (info) report.importers[rel(id)] = [...info.importers, ...info.dynamicImporters].map(rel);
      }
      const banned = new Map<string, ReliantOnlyRule>();
      for (const item of Object.values(bundle)) {
        if (item.type === "asset") {
          report.assets.push({ fileName: item.fileName, bytes: typeof item.source === "string" ? Buffer.byteLength(item.source) : item.source.byteLength });
          continue;
        }
        report.chunks.push({ fileName: item.fileName, bytes: Buffer.byteLength(item.code), modules: item.moduleIds.map(rel) });
        for (const id of item.moduleIds) {
          const rule = reliantOnlyRule(id, root);
          if (rule) banned.set(id, rule);
        }
      }
      const out = process.env.DEMO_BUNDLE_REPORT;
      if (out) fs.writeFileSync(path.resolve(out), JSON.stringify(report, null, 2));
      if (banned.size === 0) return;

      // Where the demo's graph crosses into Reliant-only code: each import
      // from an allowed module to a banned one, found by a walk from the
      // entries. Cutting those imports is the fix; everything behind them
      // goes with them.
      const crossings = new Map<string, Set<string>>();
      const seen = new Set<string>();
      const queue = [...this.getModuleIds()].filter((id) => this.getModuleInfo(id)?.isEntry);
      while (queue.length > 0) {
        const id = queue.shift()!;
        if (seen.has(id)) continue;
        seen.add(id);
        const info = this.getModuleInfo(id);
        if (!info) continue;
        for (const next of [...info.importedIds, ...info.dynamicallyImportedIds]) {
          if (banned.has(next) && !banned.has(id)) {
            const key = `${rel(id)} → ${rel(next)} (${banned.get(next)!.why})`;
            crossings.set(key, crossings.get(key) ?? new Set());
          }
          if (!banned.has(next)) queue.push(next);
        }
      }
      this.error(
        `the forge demo bundle contains ${banned.size} Reliant-only modules (vite-plugin-demo-bundle.ts RELIANT_ONLY). ` +
          `They arrive through these imports; cut each from the demo's graph:\n${[...crossings.keys()].map((c) => `  ${c}`).join("\n")}\n` +
          `Every banned module: ${[...banned.keys()].map(rel).join(", ")}`,
      );
    },
  };
}
