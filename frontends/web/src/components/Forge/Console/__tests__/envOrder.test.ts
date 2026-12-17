// Copyright (c) 2025 Reliant Labs

/** One environment order across the console: the pipeline, the other long-lived ones, then the ephemeral. */

import { describe, expect, it } from "vitest";

import { compareEnvs, orderEnvs, orderEnvsBy, PIPELINE_ORDER } from "../envOrder";

describe("orderEnvs", () => {
  it("lists the pipeline dev → qa/e2e → staging → preprod → canary → prod, then the other long-lived environments by name", () => {
    expect(orderEnvs(["uat", "prod", "canary", "qa", "dev", "demo", "preprod", "e2e", "staging"])).toEqual([
      "dev",
      "e2e",
      "qa",
      "staging",
      "preprod",
      "canary",
      "prod",
      "demo",
      "uat",
    ]);
  });

  it("ranks the common spellings as their stage", () => {
    expect(orderEnvs(["production", "development", "stage"])).toEqual(["development", "stage", "production"]);
  });

  it("does not mutate its input", () => {
    const names = ["prod", "dev"];
    orderEnvs(names);
    expect(names).toEqual(["prod", "dev"]);
  });

  it("keeps one order whatever order the names arrive in", () => {
    const expected = ["dev", "e2e", "staging", "prod"];
    expect(orderEnvs(["e2e", "prod", "staging", "dev"])).toEqual(expected);
    expect(orderEnvs(["staging", "dev", "e2e", "prod"])).toEqual(expected);
  });

  it("lets a host's explicit order lead, the rest following in the console's order", () => {
    expect(orderEnvs(["dev", "staging", "prod", "e2e"], { lead: ["prod"] })).toEqual(["prod", "dev", "e2e", "staging"]);
  });

  it("is the pipeline constant's order", () => {
    const stages = PIPELINE_ORDER.flat();
    expect(orderEnvs([...stages].reverse())).toEqual(PIPELINE_ORDER.flatMap((names) => [...names].sort()));
  });
});

describe("orderEnvsBy", () => {
  it("puts ephemeral and preview environments last, by name, even one named like a stage", () => {
    const envs = [
      { name: "pr-9", preview: true },
      { name: "prod", preview: false },
      { name: "dev", preview: true },
      { name: "e2e", preview: false },
      { name: "pr-10", preview: true },
    ];
    expect(orderEnvsBy(envs, (env) => ({ name: env.name, ephemeral: env.preview })).map((env) => env.name)).toEqual([
      "e2e",
      "prod",
      "dev",
      "pr-10",
      "pr-9",
    ]);
  });
});

describe("compareEnvs", () => {
  it("sorts with Array.prototype.sort", () => {
    expect([{ name: "prod" }, { name: "dev" }].sort((a, b) => compareEnvs(a, b)).map((env) => env.name)).toEqual([
      "dev",
      "prod",
    ]);
  });
});
