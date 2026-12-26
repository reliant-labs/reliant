// Copyright (c) 2026 Reliant Labs

/**
 * The words the change page reads its versions, results and history in
 * (changeModel.ts): a variant's value without JSON quotes, who gets each
 * version under every mode, the shared scale of the result bars, and an audit
 * diff's stored shapes as the page says them elsewhere.
 */

import { describe, expect, it } from "vitest";

import type { Change } from "@/services/controlPlane/changes/changesTypes";

import { deliveryPhrase, diffValueText, rateScale, valuesWorthShowing, variantAudience, variantValueText } from "../changeModel";

function change(overrides: Partial<Change> = {}): Change {
  return {
    id: "chg-1",
    orgId: "org-1",
    environmentId: "env-prod",
    project: "shop",
    key: "hero-copy",
    description: "",
    mode: "off",
    unit: "visitor",
    audience: null,
    percentBp: 0,
    split: [],
    everyoneVariant: "",
    rolloutVariant: "",
    preview: [],
    metric: null,
    currentRun: null,
    revision: 1,
    createdAt: null,
    updatedAt: null,
    createdBy: "",
    updatedBy: "",
    declaration: {
      type: "string",
      defaultVariant: "current",
      variants: [
        { name: "current", valueJson: '"current"' },
        { name: "deploy", valueJson: '"deploy"' },
        { name: "factory", valueJson: '"factory"' },
      ],
      description: "",
      previewUrl: "",
    },
    approvalRequired: false,
    autopilotMayStop: false,
    ...overrides,
  };
}

describe("variantValueText", () => {
  it("unquotes a string and leaves every other value as declared", () => {
    expect(variantValueText('"Free shipping on orders over $50"')).toBe("Free shipping on orders over $50");
    expect(variantValueText("true")).toBe("true");
    expect(variantValueText('{"a":1}')).toBe('{"a":1}');
    expect(variantValueText("not json")).toBe("not json");
  });
});

describe("valuesWorthShowing", () => {
  it("is false when every value is its own name, as a hero id change declares them", () => {
    expect(valuesWorthShowing(change().declaration!)).toBe(false);
    expect(valuesWorthShowing({ variants: [{ name: "on", valueJson: "true" }] })).toBe(true);
  });
});

describe("variantAudience", () => {
  it("gives the default to everyone while the change is off, previews included", () => {
    const off = change({ preview: [{ unitHash: "aa", variant: "deploy", label: "priya" }] });
    expect(variantAudience(off, "current")).toEqual(["Everyone"]);
    expect(variantAudience(off, "deploy")).toEqual([]);
  });

  it("says who previews what, and everyone else gets the default", () => {
    const preview = change({ mode: "preview", preview: [{ unitHash: "aa", variant: "deploy", label: "priya" }, { unitHash: "bb", variant: "deploy", label: "jon" }] });
    expect(variantAudience(preview, "deploy")).toEqual(["2 teammates preview it"]);
    expect(variantAudience(preview, "current")).toEqual(["Everyone else"]);
    expect(variantAudience(preview, "factory")).toEqual([]);
  });

  it("splits a rollout between its share and everyone else", () => {
    const rollout = change({ mode: "rollout", percentBp: 2500, rolloutVariant: "deploy" });
    expect(variantAudience(rollout, "deploy")).toEqual(["25% of visitors"]);
    expect(variantAudience(rollout, "current")).toEqual(["Everyone else"]);
    expect(variantAudience({ ...rollout, percentBp: 10000 }, "current")).toEqual(["Callers without a unit ID"]);
  });

  it.each(["rollout", "experiment"] as const)("keeps the default fallback in a targeted 100%% %s", (mode) => {
    const targeted = change({
      mode,
      percentBp: 10000,
      audience: { attribute: "plan", in: ["pro"] },
      rolloutVariant: "deploy",
      split: [{ variant: "deploy", weightBp: 10000 }],
    });
    expect(variantAudience(targeted, "current")).toEqual(["Excluded callers or callers without a unit ID"]);
    expect(variantAudience(targeted, "deploy")).toEqual([mode === "rollout" ? "100% of eligible visitors" : "100% of the comparison"]);
    expect(deliveryPhrase(targeted)).toBe(mode === "rollout" ? "100% of eligible visitors get deploy" : "100% of eligible visitors are in the comparison");
    expect(variantAudience({ ...targeted, audience: null }, "current")).toEqual(["Callers without a unit ID"]);
    if (mode === "experiment") {
      expect(variantAudience({ ...targeted, split: [{ variant: "current", weightBp: 10000 }] }, "current")).toEqual(["100% of the comparison", "Excluded callers or callers without a unit ID"]);
    }
  });

  it.each(["rollout", "experiment"] as const)("reads %s targeting from the active run, not the next draft", (mode) => {
    const live = change({
      mode,
      unit: "account",
      audience: null,
      percentBp: 10000,
      rolloutVariant: "deploy",
      currentRun: {
        id: "r1",
        kind: mode,
        unit: "visitor",
        audience: { attribute: "plan", in: ["pro"] },
        split: [{ variant: "deploy", weightBp: 10000 }],
        variants: [],
        defaultVariant: "current",
        metric: null,
        startedAt: null,
        endedAt: null,
        endedReason: "",
        startedBy: "",
        approvedBy: "",
        approvalMethod: "",
      },
    });
    expect(deliveryPhrase(live)).toBe(mode === "rollout" ? "100% of eligible visitors get deploy" : "100% of eligible visitors are in the comparison");
    expect(variantAudience(live, "current")).toEqual(["Excluded callers or callers without a unit ID"]);
    expect(variantAudience(live, "deploy")).toEqual([mode === "rollout" ? "100% of eligible visitors" : "100% of the comparison"]);

    // A newly targeted draft must not make an untargeted run look targeted.
    const untargeted = { ...live, audience: live.currentRun!.audience, currentRun: { ...live.currentRun!, audience: null } };
    expect(deliveryPhrase(untargeted)).toBe(mode === "rollout" ? "100% of visitors get deploy" : "100% of visitors are in the comparison");
    expect(variantAudience(untargeted, "current")).toEqual(["Callers without a unit ID"]);
    expect(variantAudience(untargeted, "deploy")).toEqual([mode === "rollout" ? "100% of visitors" : "100% of the comparison"]);
  });

  it("reads an experiment's arms from its run", () => {
    const experiment = change({
      mode: "experiment",
      percentBp: 10000,
      split: [{ variant: "current", weightBp: 10000 }],
      currentRun: {
        id: "r1",
        kind: "experiment",
        unit: "visitor",
        audience: null,
        split: [
          { variant: "current", weightBp: 5000 },
          { variant: "factory", weightBp: 5000 },
        ],
        variants: [],
        defaultVariant: "current",
        metric: null,
        startedAt: null,
        endedAt: null,
        endedReason: "",
        startedBy: "",
        approvedBy: "",
        approvalMethod: "",
      },
    });
    expect(variantAudience(experiment, "factory")).toEqual(["50% of the comparison"]);
    expect(variantAudience(experiment, "current")).toEqual(["50% of the comparison", "Callers without a unit ID"]);
    expect(variantAudience(experiment, "deploy")).toEqual([]);
  });

  it("gives everyone one version, and says so beside a teammate previewing another", () => {
    const everyone = change({ mode: "everyone", everyoneVariant: "factory" });
    expect(variantAudience(everyone, "factory")).toEqual(["Everyone"]);
    expect(variantAudience({ ...everyone, preview: [{ unitHash: "aa", variant: "deploy", label: "" }] }, "factory")).toEqual(["Everyone else"]);
  });
});

describe("rateScale", () => {
  it("spans the versions' intervals with a margin, so close rates do not collapse to one spot", () => {
    const scale = rateScale([
      { ciLow: 0.321, ciHigh: 0.345, windowComplete: 5630 },
      { ciLow: 0.359, ciHigh: 0.384, windowComplete: 5571 },
    ]);
    expect(scale.lo).toBeCloseTo(0.321 - 0.063 * 0.25);
    expect(scale.hi).toBeCloseTo(0.384 + 0.063 * 0.25);
  });

  it("ignores a version nobody has finished, and falls back to the whole range", () => {
    expect(rateScale([{ ciLow: 0, ciHigh: 1, windowComplete: 0 }])).toEqual({ lo: 0, hi: 1 });
    expect(rateScale([{ ciLow: 0.001, ciHigh: 0.002, windowComplete: 10 }]).lo).toBe(0);
  });
});

describe("diffValueText", () => {
  it("reads control-plane's stored shapes as words", () => {
    expect(diffValueText("percent_bp", 2500)).toBe("25%");
    expect(diffValueText("mode", "rollout")).toBe("Percentage");
    expect(diffValueText("unit", "visitor")).toBe("Visitors");
    expect(diffValueText("split", [{ variant: "control", weight_bp: 5000 }, { variant: "on", weight_bp: 5000 }])).toBe("control 50% / on 50%");
    expect(diffValueText("preview", [{ unit_hash: "aa", variant: "on" }])).toBe("1 person");
    expect(diffValueText("preview", [])).toBe("none");
    expect(diffValueText("metric", { event: "purchase", window_hours: 24 })).toBe("purchase within 24h");
    expect(diffValueText("audience", { attribute: "plan", in: ["pro", "team"] })).toBe("plan is pro, team");
    expect(diffValueText("everyone_variant", "")).toBe("none");
    expect(diffValueText("percent", "10%")).toBe("10%");
    expect(diffValueText("something_new", { a: 1 })).toBe('{"a":1}');
  });
});
