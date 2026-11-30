/**
 * How `monacoManager` loads the editor chunk: `import()` of `./monacoBundle`,
 * its one importer (`monacoImports.guard.test.ts`), so the editor stays a
 * chunk no page pays for until it opens one.
 *
 * A module of its own so the forge demo can load a smaller editor: its twin,
 * `monacoBundleLoader.demo.ts`, loads `./monacoDemoBundle` instead.
 */
export const loadMonacoBundle = () => import("./monacoBundle");
