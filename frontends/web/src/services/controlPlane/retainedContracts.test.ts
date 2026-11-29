// Copyright (c) 2026 Reliant Labs

import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

import { MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { VulnerabilityService } from "@/gen/controlplane/services/vulnerability/v1/vulnerability_pb";

// Removing a UI does not retire the control-plane clients it used. Check the
// generated descriptors as well as the authentication declarations in their input.
describe("retained control-plane contracts", () => {
  it("retains the ML read clients and every RPC's authentication declaration", () => {
    for (const name of ["getMlFleet", "getMlPool", "getMlNode", "getMlDevice", "getMlModel", "getMlRun"]) {
      expect(MlEarlyAccessService.method).toHaveProperty(name);
    }
    for (const service of ["ml_early_access", "vulnerability"]) {
      const source = readFileSync(`../../proto-vendor/controlplane/services/${service}/v1/${service}.proto`, "utf8");
      const rpcs = source.split(/\n {2}rpc\s+/).slice(1);
      expect(rpcs.length).toBeGreaterThan(0);
      for (const rpc of rpcs) expect(rpc.split("\n  }")[0]).toMatch(/auth_required:\s*true/);
    }
    expect(VulnerabilityService.method).toHaveProperty("getVulnerabilityPortfolio");
  });
});
