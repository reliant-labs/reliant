// Copyright (c) 2026 Reliant Labs

/**
 * The group world's experiments story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 * In the split world each app declares its own changes, as three apps would:
 * shop all of the shop story's, billing only checkout.payment_retry (its
 * service charges the order) and search only home.hero. Both collide with
 * shop's, so the group shows them `app/key` while shop's other keys stay as
 * they are; and a new change in billing is offered billing's keys alone.
 */

import { ChangesService } from "@/gen/controlplane/services/changes/v1/changes_pb";

import type { FixturePack } from "../../transport";
import { groupTweak } from "../multiApp";

/** The change keys each non-shop app declares in the split world. */
export const SPLIT_CHANGE_KEYS: Readonly<Record<string, readonly string[]>> = {
  billing: ["checkout.payment_retry"],
  search: ["home.hero"],
};

groupTweak(
  ChangesService,
  "ListChanges",
  (app, answer, _method, world) => {
    const keys = SPLIT_CHANGE_KEYS[app.app];
    if (!world.split || !keys) return answer;
    const res = answer as unknown as { changes: { key: string }[] };
    res.changes = res.changes.filter((change) => keys.includes(change.key));
    return answer;
  },
  (app) => app.app !== "shop"
);

export function overlays(_opts: { split: boolean }): FixturePack[] {
  return [];
}
