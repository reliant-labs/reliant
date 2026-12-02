// Copyright (c) 2026 Reliant Labs

/**
 * handlers/reliant/gtm.ts in the forge demo's bundle (a demo twin,
 * vite-plugin-demo-bundle.ts): GTM is early access, and the public demo never
 * carries it. Not its handlers, its sample data (../../data/gtm*) or its
 * generated service (gen/reliant/v1/gtm*_pb): DEMO_FORBIDDEN fails the demo
 * build on any of them. So the demo's app layer (../../app.ts) answers
 * GtmService as the server answers an org off GTM's allowlist:
 * GetGtmAccess says not enabled, and no GTM rpc is a named exception to the
 * read-only guard. The rest of GtmService is unanswerable by construction:
 * calling it needs the generated service, which the bundle cannot hold, and
 * an rpc no fixture answers is Unimplemented, never sample data.
 *
 * Keyed by name, not served through the generated service, for that reason;
 * the transport completes `{ enabled: false }` into GetGtmAccess's response.
 */

import type * as Real from "./gtm";

/** GetGtmAccess's key, as GtmService names it (pkg.Service/Method). */
const GET_GTM_ACCESS = "reliant.v1.GtmService/GetGtmAccess";

export const GTM_ANSWERS: readonly (typeof Real.GTM_ANSWERS)[number][] = [];

export const GTM_SERVICES: typeof Real.GTM_SERVICES = [];

export const gtmHandlers: typeof Real.gtmHandlers = () => ({ [GET_GTM_ACCESS]: () => ({ enabled: false }) });
