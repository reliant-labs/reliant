// Copyright (c) 2026 Reliant Labs

/**
 * MlEarlyAccessService's handlers (./ml.ts) loaded by the first ML read: the ML
 * world is about half of the shop pack, and only the ML pages ask for it.
 */
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import { MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import type { PackScope } from "./scope";

export function lazyMlHandlers(scope: PackScope): MockHandlers {
  let world: Promise<MockHandlers> | undefined;
  const load = () => (world ??= import("./ml").then(({ mlHandlers }) => mlHandlers(undefined, scope)));
  return Object.fromEntries(
    MlEarlyAccessService.methods.map((method) => {
      const key = `${MlEarlyAccessService.typeName}/${method.name}`;
      return [key, async (req: unknown) => (await load())[key](req)];
    }),
  );
}
