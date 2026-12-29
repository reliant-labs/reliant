// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// The forge runtime config document, read by the runtime itself.
//
// `<basePath>/config.js` sets `window.__FORGE_CONFIG__` to a flat
// `{KEY: "value"}` map: per-env values forge renders (dev, Firebase, a
// bucket) or the control plane writes (hosted). An app reads its own keys
// through the generated config_gen.ts. A few keys are the RUNTIME's — values
// forge derives from the frontend's declaration that the runtime acts on
// without any app code (the release handshake's FORGE_RELEASE and SKEW_*) —
// and those are read here, so an app gets the behaviour by upgrading the
// package, not by editing a file it owns.
//
// DOM-free (globalThis, never window), so it is safe in the interceptors
// entry point: under React Native or SSR there is no document and every key
// reads as absent.

/** The global config.js assigns. */
export const FORGE_CONFIG_GLOBAL = "__FORGE_CONFIG__";

/**
 * The value of one runtime config key, or undefined when the document is
 * absent or the key is missing or not a string (the document is a flat
 * string map; anything else is not forge's).
 */
export function runtimeConfigValue(key: string): string | undefined {
  const doc = (globalThis as Record<string, unknown>)[FORGE_CONFIG_GLOBAL];
  if (doc === null || typeof doc !== "object") {
    return undefined;
  }
  const value = (doc as Record<string, unknown>)[key];
  return typeof value === "string" ? value : undefined;
}
