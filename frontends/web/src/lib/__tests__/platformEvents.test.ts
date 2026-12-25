// Copyright (c) 2025 Reliant Labs

import { describe, expect, it } from "vitest";

import {
  eventGroupId,
  eventPatternMatches,
  groupByEventFamily,
  isEventSelected,
  mergeSchemas,
  setEventsSelected,
} from "../platformEvents";
import type { JsonSchema } from "../jsonSchema";

const KNOWN = ["release.cut", "release.promoted", "release.rolled_back", "release.health_verdict", "gate.recorded", "issue.new", "issue.regressed", "alert.firing"];

describe("platform event families", () => {
  it("groups types the way a person thinks of them, a health verdict under Health rather than Releases", () => {
    const groups = groupByEventFamily([...KNOWN, "vulnerability.found", "sbom.recorded", "test_run.recorded", "site_audit.completed", "quota.exceeded"], (t) => t);
    expect(groups.map((g) => [g.label, g.items])).toEqual([
      ["Releases", ["release.cut", "release.promoted", "release.rolled_back"]],
      ["Health", ["release.health_verdict", "gate.recorded"]],
      ["Issues & alerts", ["issue.new", "issue.regressed", "alert.firing"]],
      ["Security", ["vulnerability.found", "sbom.recorded"]],
      ["Tests", ["test_run.recorded", "site_audit.completed"]],
      ["Quota", ["quota.exceeded"]],
    ]);
  });

  it("puts a type control-plane adds later in its family's group, or a group of its own family", () => {
    expect(eventGroupId("release.frozen")).toBe("releases");
    expect(eventGroupId("issue.reopened")).toBe("issues");
    expect(eventGroupId("brand_new.thing")).toBe("family:brand_new");
    expect(groupByEventFamily(["brand_new.thing", "brand_new.other"], (t) => t)).toEqual([
      { id: "family:brand_new", label: "Brand new", items: ["brand_new.thing", "brand_new.other"] },
    ]);
  });

  it("matches events as the server does: exact, a family wildcard, or everything", () => {
    expect(eventPatternMatches("release.*", "release.cut")).toBe(true);
    expect(eventPatternMatches("release.*", "release_notes.cut")).toBe(false);
    expect(eventPatternMatches("*", "issue.new")).toBe(true);
    expect(eventPatternMatches("issue.new", "issue.newer")).toBe(false);
  });
});

describe("selecting events", () => {
  it("turns types on in order, once", () => {
    expect(setEventsSelected(["issue.new"], ["issue.regressed", "issue.new"], true, KNOWN)).toEqual(["issue.new", "issue.regressed"]);
  });

  it("turning off a type a wildcard selects keeps the wildcard's other types on", () => {
    const next = setEventsSelected(["release.*", "issue.new"], ["release.promoted"], false, KNOWN);
    expect(next).toEqual(["release.cut", "release.rolled_back", "release.health_verdict", "issue.new"]);
    expect(isEventSelected(next, "release.promoted")).toBe(false);
    expect(isEventSelected(next, "release.cut")).toBe(true);
  });

  it("a group turned off clears every type of it", () => {
    expect(setEventsSelected(["issue.new", "issue.regressed", "alert.firing"], ["issue.new", "issue.regressed"], false, KNOWN)).toEqual(["alert.firing"]);
  });
});

describe("the union of payload schemas", () => {
  const envelope = (data: JsonSchema, event: string): JsonSchema => ({
    type: "object",
    required: ["event", "data"],
    properties: { event: { type: "string", enum: [event] }, data },
  });

  it("offers every field any selected event declares, and the events of all of them", () => {
    const merged = mergeSchemas([
      envelope({ type: "object", required: ["verdict"], properties: { verdict: { type: "string" }, project: { type: "string" } } }, "release.health_verdict"),
      envelope({ type: "object", required: ["issue"], properties: { issue: { type: "object", properties: { title: { type: "string" } } }, project: { type: "string" } } }, "issue.new"),
    ])!;
    expect(Object.keys(merged.properties!.data!.properties!)).toEqual(["verdict", "project", "issue"]);
    expect(merged.properties!.data!.required).toEqual([]);
    expect(merged.properties!.event!.enum).toEqual(["release.health_verdict", "issue.new"]);
  });

  it("leaves a field the events type differently untyped", () => {
    const merged = mergeSchemas([
      { type: "object", properties: { pr: { type: "integer", description: "The PR." } } },
      { type: "object", properties: { pr: { type: "string" } } },
    ])!;
    expect(merged.properties!.pr).toEqual({ description: "The PR." });
  });

  it("is undefined with nothing to merge", () => {
    expect(mergeSchemas([undefined])).toBeUndefined();
  });
});
