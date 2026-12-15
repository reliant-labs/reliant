/**
 * How `monacoManager` loads the editor chunk: `import()` of `./monacoBundle`,
 * its one importer (`monacoImports.guard.test.ts`), so the editor stays a
 * chunk no page pays for until it opens one.
 */
export const loadMonacoBundle = () => import("./monacoBundle");
