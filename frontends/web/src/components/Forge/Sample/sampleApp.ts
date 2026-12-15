// Copyright (c) 2026 Reliant Labs

/**
 * The sample app the forge tour walks inside the signed-in shell
 * (Onboarding/journeys/forge.tsx): the demo's shop, at
 * `/forge/p/sample_shop/…`, rendered by the shell's real nav and console
 * pages.
 *
 * The name is reserved by construction: a forge project name is
 * `^[a-z][a-z0-9-]{0,62}$`, so no real app can be called `sample_shop`, and
 * nothing keyed by it (a query, a remembered pick, a page view) can be
 * mistaken for a person's own app. The public demo host keeps `shop`: it has
 * no apps of anyone's to confuse it with.
 *
 * Its DATA comes from its TransportScope (src/fixtures/scope.tsx appScope):
 * the shop fixture pack, told for this name, every id it mints prefixed with
 * SAMPLE_ID_PREFIX. Every consumer reads the name from this module.
 *
 * In FIXTURE MODE (lib/fixturesConfig.ts: the hosted preview, the visual
 * harness) there is no person's data to keep apart: the whole world is the
 * shop pack, and its app is FIXTURE_APP. The tour walks that app there
 * (tourSampleApp), so it is on the console it is actually showing, and no
 * scoped `sample_shop` is minted beside it.
 *
 * This module imports only lib/fixturesConfig.ts, which imports nothing, so
 * anything may read it (lib/sampleGuard.ts, the live transport's backstop,
 * included) without pulling in the pack.
 */

import { isFixtureMode } from "@/lib/fixturesConfig";

export const SAMPLE_APP = "sample_shop";

/**
 * The fixture world's own app: the project the shop pack tells its story for
 * by default (fixtures/shop/handlers/scope.ts DEMO_PROJECT), in fixture mode
 * and on the public demo host. The pack and the tour read it from here.
 */
export const FIXTURE_APP = "shop";

/**
 * The app the forge tour walks in the signed-in shell: the fixture world's own
 * (FIXTURE_APP) in fixture mode, where every app is sample data, else the
 * scoped sample (SAMPLE_APP), kept apart from the person's own apps.
 */
export function tourSampleApp(): string {
  return isFixtureMode() ? FIXTURE_APP : SAMPLE_APP;
}

/** What the shell calls it where it names an app (the switcher, a breadcrumb). */
export const SAMPLE_APP_LABEL = "shop (sample)";

/**
 * What every id the sample's pack mints starts with (an environment's, a
 * release's, a run's, …). `_` is illegal in forge names and in UUIDs, so no
 * real id has it, and a sample id that leaks to the live backends is refused
 * there (lib/sampleGuard.ts).
 */
export const SAMPLE_ID_PREFIX = "sample_";

/** Whether `app` is the tour's sample: never a person's own app. */
export function isSampleApp(app: string | null | undefined): boolean {
  return app === SAMPLE_APP;
}

/** How the console names `app` where it shows its name: the sample by its label, anything else as is. */
export function appDisplayName(app: string): string {
  return isSampleApp(app) ? SAMPLE_APP_LABEL : app;
}
