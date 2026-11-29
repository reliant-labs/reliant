/**
 * lib/monacoBundleLoader.ts in the forge demo's bundle (a demo twin,
 * vite-plugin-demo-bundle.ts): the demo's editor is Monaco with sql and pgsql
 * only (`./monacoDemoBundle`), not the app's every language and language
 * service (`./monacoBundle`), which never enters the demo build.
 */

import type * as Real from "./monacoBundleLoader";

export const loadMonacoBundle: typeof Real.loadMonacoBundle = () => import("./monacoDemoBundle");
