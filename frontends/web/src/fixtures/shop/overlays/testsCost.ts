// Copyright (c) 2026 Reliant Labs

/**
 * Tests › Cost's states in the console preview (/forge-pane-preview), by
 * `?scenario=`: GetTestCost answered from the Cost page's fixtures
 * (components/Forge/Tests/costFixtures.ts) and the test features
 * GetCapabilities advertises beside it. shop's story records no CI cost, so
 * without one of these the page says this control plane does not rank it.
 *
 *   /forge-pane-preview?scenario=tests-cost&path=/forge/p/shop/tests/cost
 */

import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { fixtureCostWire, fixtureTestFeatures, type CostScenario } from "@/components/Forge/Tests/costFixtures";
import { GET_TEST_COST, TestsCostService } from "@/services/controlPlane/tests/costService";
import type { WireCostRequest } from "@/services/controlPlane/tests/wire";

import { answering } from "../../overlay";
import type { FixturePack } from "../../transport";
import { demoNow } from "../shopStory";

const DAY_SECONDS = 86_400;

function costOverlay(scenario: CostScenario): FixturePack {
  return answering(`console.tests-cost-${scenario}`, [TestsCostService.method.getTestCost, DeployService.method.getCapabilities], (method, request) => {
    if (`${method.parent.typeName}/${method.name}` !== GET_TEST_COST) return { testFeatures: fixtureTestFeatures(scenario) };
    if (scenario === "absent") return {};
    const req = request as WireCostRequest;
    return fixtureCostWire(scenario, { windowDays: Number(req.window?.seconds ?? 0n) / DAY_SECONDS, event: (req.event || undefined) as never }, { now: demoNow(), project: req.project || "shop" });
  });
}

export const testsCostOverlays = {
  "tests-cost": costOverlay("full"),
  "tests-cost-no-cpu": costOverlay("no-cpu"),
  "tests-cost-no-candidates": costOverlay("no-candidates"),
  "tests-cost-empty": costOverlay("empty"),
  "tests-cost-absent": costOverlay("absent"),
} satisfies Record<string, FixturePack>;
