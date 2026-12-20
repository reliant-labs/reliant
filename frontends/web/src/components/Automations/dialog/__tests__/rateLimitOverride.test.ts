// Copyright (c) 2025 Reliant Labs

/**
 * A declared trigger's own rate_limit in the automation dialog's per-trigger
 * exceptions: prefilled from what an activation stores, and sent on Enable
 * as EnableWorkflow's WorkflowTriggerOverride.rate_limit — unset when
 * untouched (the server keeps the stored one), zero to clear it back to the
 * workflow's, the typed limit otherwise.
 */

import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";

import type { MessageInitShape } from "@bufbuild/protobuf";
import { TriggerRateLimitSchema, TriggerSchema, WorkflowTriggerSchema } from "@/gen/reliant/v1/trigger_pb";
import { enableWorkflowRequest, triggerFromProto } from "@/hooks/trigger-model";
import { prefillFromActivations, rateLimitInput } from "../DeclaredAutomationForm";

function activation(fields: MessageInitShape<typeof TriggerSchema>) {
  return triggerFromProto(create(TriggerSchema, { id: "t1", name: "investigate · issue", projectId: "p1", daemonId: "d1", workflowTrigger: "issue", enabled: true, ...fields }));
}

describe("rate limit override", () => {
  it("reads an activation's own rate_limit, and none when it sets none", () => {
    expect(activation({ rateLimit: create(TriggerRateLimitSchema, { runs: 2, per: "1h" }) }).rateLimit).toEqual({ runs: 2, per: "1h" });
    expect(activation({}).rateLimit).toBeUndefined();
  });

  it("prefills a stored rate_limit as a per-trigger exception", () => {
    const declared = [create(WorkflowTriggerSchema, { name: "issue", rateLimit: { runs: 6, per: "1h" }, source: { case: "integration", value: { integration: "reliant_cloud" } } })];
    const stored = activation({ rateLimit: create(TriggerRateLimitSchema, { runs: 2, per: "30m" }) });
    expect(prefillFromActivations([stored], declared).overrides.issue).toEqual({ rateLimit: { runs: "2", per: "30m" } });
    expect(prefillFromActivations([activation({})], declared).overrides.issue).toBeUndefined();
  });

  it("sends unset when untouched, zero to clear, the limit otherwise", () => {
    expect(rateLimitInput({})).toBeUndefined();
    expect(rateLimitInput({ rateLimit: { runs: "", per: "1h" } })).toEqual({ runs: 0, per: "" });
    expect(rateLimitInput({ rateLimit: { runs: " 12 ", per: " 24h " } })).toEqual({ runs: 12, per: "24h" });
  });

  it("carries the override's rate_limit on the EnableWorkflow request", () => {
    const req = enableWorkflowRequest({ workflow: "investigate", projectId: "p1", overrides: [{ trigger: "issue", rateLimit: { runs: 3, per: "1h" } }, { trigger: "alert" }] });
    expect(req.overrides?.[0]?.rateLimit).toEqual({ runs: 3, per: "1h" });
    expect(req.overrides?.[1]?.rateLimit).toBeUndefined();
  });
});
