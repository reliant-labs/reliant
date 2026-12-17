// Copyright (c) 2025 Reliant Labs

/** One environment order across the console: a declared pipeline, then by name, the ephemeral last. No name means anything. */

import { describe, expect, it } from "vitest";

import { orderEnvs, orderEnvsBy } from "../envOrder";

describe("orderEnvs", () => {
  it("is alphabetical when no pipeline is declared, whatever the names", () => {
    expect(orderEnvs(["prod", "staging", "dev", "e2e"])).toEqual(["dev", "e2e", "prod", "staging"]);
    expect(orderEnvs(["live", "beta", "alpha"])).toEqual(["alpha", "beta", "live"]);
  });

  it("does not mutate its input", () => {
    const names = ["prod", "dev"];
    orderEnvs(names);
    expect(names).toEqual(["prod", "dev"]);
  });

  it("follows a declared pipeline, then the undeclared environments by name", () => {
    const after = { staging: ["dev"], prod: ["staging"] };
    expect(orderEnvs(["prod", "qa", "staging", "demo", "dev"], { after })).toEqual(["dev", "staging", "prod", "demo", "qa"]);
  });

  it("walks a branching pipeline topologically, ties by name", () => {
    // build → (e2e, canary) → live: two stages ready at once go by name.
    const after = { e2e: ["build"], canary: ["build"], live: ["e2e", "canary"] };
    expect(orderEnvs(["live", "e2e", "canary", "build"], { after })).toEqual(["build", "canary", "e2e", "live"]);
  });

  it("ignores declared predecessors that are not being ordered", () => {
    expect(orderEnvs(["prod", "dev"], { after: { prod: ["staging"] } })).toEqual(["dev", "prod"]);
  });

  it("keeps a cycle's members together, by name, after the acyclic part", () => {
    const after = { b: ["a"], c: ["b", "d"], d: ["c"] };
    expect(orderEnvs(["d", "c", "b", "a", "z"], { after })).toEqual(["a", "b", "c", "d", "z"]);
  });

  it("keeps one order whatever order the names arrive in", () => {
    const after = { staging: ["dev"], prod: ["staging"] };
    const expected = ["dev", "staging", "prod", "e2e"];
    expect(orderEnvs(["e2e", "prod", "staging", "dev"], { after })).toEqual(expected);
    expect(orderEnvs(["staging", "dev", "e2e", "prod"], { after })).toEqual(expected);
  });

  it("lets a host's explicit order lead, the rest following in the console's order", () => {
    expect(orderEnvs(["dev", "staging", "prod", "e2e"], { lead: ["prod"] })).toEqual(["prod", "dev", "e2e", "staging"]);
  });
});

describe("orderEnvsBy", () => {
  it("puts ephemeral and preview environments last, by name, even ones in a declared pipeline", () => {
    const envs = [
      { name: "pr-9", preview: true, after: [] },
      { name: "prod", preview: false, after: ["staging"] },
      { name: "staging", preview: true, after: [] },
      { name: "e2e", preview: false, after: [] },
      { name: "pr-10", preview: true, after: [] },
    ];
    expect(
      orderEnvsBy(envs, (env) => ({ name: env.name, ephemeral: env.preview, after: env.after })).map((env) => env.name)
    ).toEqual(["e2e", "prod", "pr-10", "pr-9", "staging"]);
  });
});
