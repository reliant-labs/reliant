/**
 * The Monaco editor as the forge demo bundles it, in place of `./monacoBundle`
 * (`monacoBundleLoader.demo.ts` loads it).
 *
 * The demo's only editor is the dashboards' statement editor
 * (Forge/Observability/Dashboards/QueryEditor.tsx), in `sql` or `pgsql`. So
 * this is Monaco's editor API with its editor contributions (find, suggest,
 * folding, ...), those two languages and the editor worker. monacoBundle's
 * `import * as monaco from "monaco-editor"` also brings every other language
 * Monaco has and its TypeScript, CSS, HTML and JSON language services, whose
 * workers alone are about 2 MiB of gzip (ts.worker 1.4 MiB): more than a third
 * of the demo bundle, for editors the demo never opens.
 *
 * Without those services `monaco.typescript` (and `css`, `html`, `json`,
 * `lsp`) is absent; `configureMonacoDiagnostics` (lib/monacoTheme.ts) checks
 * for it. A demo page that edits another language adds that language's
 * `register` import here, and the bundle budget
 * (scripts/demo/bundle-budget.json) shows what it costs.
 */

import type * as Real from "./monacoBundle";
import * as editorApi from "monaco-editor/editor/editor.api";
import "monaco-editor/features/register.all";
import "monaco-editor/languages/definitions/sql/register";
import "monaco-editor/languages/definitions/pgsql/register";
import EditorWorker from "monaco-editor/editor/editor.worker?worker";

/** The editor worker, whatever the label: no language service here asks for another. */
export const workerFor: typeof Real.workerFor = () => new EditorWorker();

// `self`, as in monacoBundle.ts: Monaco's worker factory reads `globalThis.MonacoEnvironment`.
self.MonacoEnvironment = {
  getWorker: (_workerId: string, label: string): Worker => workerFor(label),
};

/** monacoBundle's `monaco` namespace, less the language services above. */
export const monaco = editorApi as typeof Real.monaco;
