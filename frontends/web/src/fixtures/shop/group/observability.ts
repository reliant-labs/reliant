// Copyright (c) 2026 Reliant Labs

/**
 * The group world's observability story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 */

import type { FixturePack } from "../../transport";

export function overlays(_opts: { split: boolean }): FixturePack[] {
  return [];
}
