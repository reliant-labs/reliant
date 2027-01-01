// Copyright (c) 2026 Reliant Labs

/**
 * GetWorkAccess's answer as the pack boots: Tasks is enabled for no org, so
 * the world shows only what everyone has. The `work` overlay grants it to the
 * shop user's org and answers the rest (./work.ts).
 */
import { WorkService } from "@/gen/reliant/v1/work_pb";

import { DEMO_ORG } from "../../shopStory";
import { serve } from "../serve";

export function workAccess(granted: boolean) {
  return (req: { orgId: string }) => ({ enabled: granted && req.orgId === DEMO_ORG });
}

export function workAccessHandlers() {
  return serve(WorkService, { getWorkAccess: workAccess(false) });
}
