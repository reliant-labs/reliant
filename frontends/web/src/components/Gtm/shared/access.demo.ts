// Copyright (c) 2026 Reliant Labs

/**
 * Gtm/shared/access.ts in the forge demo's bundle (a demo twin,
 * vite-plugin-demo-bundle.ts): GTM is early access, and the public demo never
 * carries it (DEMO_FORBIDDEN forbids components/Gtm, GTM's generated service
 * and hooks, and its fixtures). The demo's org is not entitled, so the answer
 * is the one an org off the allowlist gets, at once and without asking:
 * not enabled. The shell's nav (ShellNavBody) is the one demo module that
 * asks, and the demo's nav has no GTM area anyway (demoNavConfig.test.ts).
 */

import type * as Real from "./access";

export type GtmAccess = Real.GtmAccess;

const NO_ACCESS: GtmAccess = Object.freeze({ enabled: false, loading: false, orgId: null });

export const useGtmAccess: typeof Real.useGtmAccess = () => NO_ACCESS;
