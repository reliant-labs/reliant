import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { GetPolicyEnforcementResponseSchema, PolicyEnforcementLevel } from "@/gen/reliant/v1/org_policy_impact_pb";

import { SECTION_KEYS } from "../policyDocument";
import { canEnforce, enforcementNote, modeBadge, policyEnforcementOf, type SectionEnforcement } from "../policyEnforcement";

const answer = (sections: Array<{ section: string; level: PolicyEnforcementLevel }>) => create(GetPolicyEnforcementResponseSchema, { sections });

describe("policyEnforcementOf", () => {
  it("knows nothing without an answer", () => {
    expect(new Set(Object.values(policyEnforcementOf(undefined)))).toEqual(new Set(["unknown"]));
    expect(Object.keys(policyEnforcementOf(undefined))).toEqual([...SECTION_KEYS]);
  });

  it("reads each section's level, and an absent or unspecified one as unknown", () => {
    const got = policyEnforcementOf(
      answer([
        { section: "providers", level: PolicyEnforcementLevel.ENFORCE },
        { section: "mcp", level: PolicyEnforcementLevel.AUDIT },
        { section: "machines", level: PolicyEnforcementLevel.OFF },
        { section: "approvals", level: PolicyEnforcementLevel.UNSPECIFIED },
      ]),
    );
    expect(got).toMatchObject({ providers: "enforced", mcp: "counted", machines: "off", approvals: "unknown", spend: "unknown" });
  });

  it("calls models partly enforced: reliant answers only for the calls its own runs make", () => {
    expect(policyEnforcementOf(answer([{ section: "models", level: PolicyEnforcementLevel.ENFORCE }])).models).toBe("partly");
    expect(policyEnforcementOf(answer([{ section: "models", level: PolicyEnforcementLevel.AUDIT }])).models).toBe("counted");
  });
});

describe("the words", () => {
  const states: SectionEnforcement[] = ["enforced", "partly", "counted", "off", "unknown"];

  it("says Enforced only when the mode and the servers both do", () => {
    expect(states.filter((e) => modeBadge(true, e).label === "Enforced")).toEqual(["enforced"]);
    expect(states.filter((e) => modeBadge(false, e).label !== "Audit only")).toEqual([]);
    expect(states.filter(canEnforce)).toEqual(["enforced", "partly"]);
  });

  it("explains every Enforce that does not simply block", () => {
    expect(states.filter((e) => enforcementNote(true, e, true) === null)).toEqual(["enforced"]);
    expect(enforcementNote(true, "counted", true)).toContain("nothing is blocked");
    expect(enforcementNote(true, "unknown", false)).toContain("Don't rely on it");
  });

  it("tells only an editor what they can't choose", () => {
    expect(enforcementNote(false, "counted", true)).toContain("You can't choose Enforce");
    expect(enforcementNote(false, "counted", false)).not.toContain("choose");
  });
});
