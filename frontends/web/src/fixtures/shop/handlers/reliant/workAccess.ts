// Copyright (c) 2026 Reliant Labs

/**
 * GetWorkAccess's answer as the pack boots: off, so the world needs no tasks of
 * its own (a deployment turns Tasks off for an org with no `work` entitlement
 * when RELIANT_WORK_ALL_ORGS is false; by default every org has it). The `work`
 * overlay turns it on for the shop user's org and answers the rest (./work.ts).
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
