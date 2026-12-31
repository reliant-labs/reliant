import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { OrgPolicyEnforcement, OrgPolicySectionEnforcementSchema } from "@/gen/controlplane/services/org_policy/v1/org_policy_pb";
import { GetPolicyEnforcementResponseSchema, PolicyEnforcementLevel } from "@/gen/reliant/v1/org_policy_impact_pb";

import { SECTION_KEYS } from "../policyDocument";
import { canEnforce, enforcementNote, modeBadge, policyEnforcementOf, type SectionEnforcement } from "../policyEnforcement";

const level = { enforced: PolicyEnforcementLevel.ENFORCE, counted: PolicyEnforcementLevel.AUDIT, off: PolicyEnforcementLevel.OFF };
const gatewayLevel = { enforced: OrgPolicyEnforcement.ENFORCE, counted: OrgPolicyEnforcement.AUDIT, off: OrgPolicyEnforcement.OFF };
type Said = Partial<Record<string, keyof typeof level>>;

const reliant = (said: Said) =>
  create(GetPolicyEnforcementResponseSchema, { sections: Object.entries(said).map(([section, l]) => ({ section, level: level[l!] })) });
const gateway = (said: Said) =>
  Object.entries(said).map(([section, l]) => create(OrgPolicySectionEnforcementSchema, { section, enforcement: gatewayLevel[l!] }));

describe("policyEnforcementOf", () => {
  it("knows nothing without an answer", () => {
    const got = policyEnforcementOf(undefined, undefined);
    expect(new Set(Object.values(got))).toEqual(new Set(["unknown"]));
    expect(Object.keys(got)).toEqual([...SECTION_KEYS]);
  });

  it("reads each section from the server that applies it, and an absent or unspecified one as unknown", () => {
    const got = policyEnforcementOf(reliant({ providers: "enforced", mcp: "counted", machines: "off", spend: "enforced" }), gateway({ spend: "counted", integrations: "enforced" }));
    expect(got).toMatchObject({ providers: "enforced", mcp: "counted", machines: "off", approvals: "unknown", spend: "counted", integrations: "unknown" });
    const unspecified = [create(OrgPolicySectionEnforcementSchema, { section: "spend" })];
    expect(policyEnforcementOf(undefined, unspecified).spend).toBe("unknown");
  });

  // Turning the gateway's switch on makes "partly" "enforced", with no change to the page.
  it.each([
    ["enforced", "enforced", "enforced"],
    ["enforced", "counted", "partly-counted"],
    ["enforced", "off", "partly-off"],
    ["enforced", undefined, "partly"],
    // The gateway judges every call that reaches it, a chat's included.
    ["counted", "enforced", "enforced"],
    [undefined, "enforced", "enforced"],
    ["counted", "counted", "counted"],
    ["off", "counted", "counted"],
    ["off", "off", "off"],
    // One side silent: nobody can say nothing is blocked.
    ["counted", undefined, "resolution-counted"],
    ["off", undefined, "resolution-off"],
    [undefined, "counted", "unknown"],
  ] as const)("models: reliant %s, gateway %s is %s", (r, g, want) => {
    expect(policyEnforcementOf(r && reliant({ models: r }), g && gateway({ models: g })).models).toBe(want);
  });

  it.each([
    ["resolution-counted", "only counts what it would block"],
    ["resolution-off", "neither blocks nor counts the choice"],
  ] as const)("keeps other model calls unconfirmed while the gateway does not answer (%s)", (state, behavior) => {
    expect(canEnforce(state)).toBe(false);
    expect(modeBadge(true, state)).toEqual({ label: "Not confirmed", variant: "warning" });
    for (const enforceMode of [true, false]) {
      for (const editable of [true, false]) {
        const note = enforcementNote(enforceMode, state, editable);
        expect(note).toContain(enforceMode ? "Set to Enforce" : "Audit mode");
        expect(note).toContain(behavior);
        expect(note).toContain("Not confirmed for other calls");
        expect(note).not.toContain("nothing is blocked");
        expect(note?.includes("You can't choose Enforce")).toBe(!enforceMode && editable);
      }
    }
  });
});

describe("the words", () => {
  const states: SectionEnforcement[] = ["enforced", "partly", "partly-counted", "partly-off", "resolution-counted", "resolution-off", "counted", "off", "unknown"];

  it("says Enforced only when the mode and the servers both do", () => {
    expect(states.filter((e) => modeBadge(true, e).label === "Enforced")).toEqual(["enforced"]);
    expect(states.filter((e) => modeBadge(false, e).label !== "Audit only")).toEqual([]);
    expect(states.filter(canEnforce)).toEqual(["enforced", "partly", "partly-counted", "partly-off"]);
  });

  it("explains every Enforce that does not simply block", () => {
    expect(states.filter((e) => enforcementNote(true, e, true) === null)).toEqual(["enforced"]);
    expect(enforcementNote(true, "counted", true)).toContain("nothing is blocked");
    expect(enforcementNote(true, "partly", true)).toContain("Not confirmed for other calls");
    expect(enforcementNote(true, "partly-counted", true)).toContain("only counted for now, not refused");
    expect(enforcementNote(true, "unknown", false)).toContain("Don't rely on it");
  });

  it("tells only an editor what they can't choose", () => {
    expect(enforcementNote(false, "counted", true)).toContain("You can't choose Enforce");
    expect(enforcementNote(false, "counted", false)).not.toContain("choose");
  });
});
