// Copyright (c) 2026 Reliant Labs

/**
 * What the servers do with each policy section today, and the words the
 * Policies page says it in. A section blocks something only when its own mode
 * is Enforce AND the platform's switch for it is too; the switch is the
 * servers' to report (OrgPolicyImpactService.GetPolicyEnforcement), so a rule
 * that starts being enforced needs no change here. A section no server
 * answers for is "unknown", which is never shown as enforced. Pure: no React,
 * no requests.
 */

import { PolicyEnforcementLevel, type GetPolicyEnforcementResponse } from "@/gen/reliant/v1/org_policy_impact_pb";

import { SECTION_KEYS, type SectionKey } from "./policyDocument";

export type SectionEnforcement =
  /** A rule set to Enforce blocks. */
  | "enforced"
  /** It blocks where a chat or an automation picks its model; no server said what happens to other calls (models). */
  | "partly"
  /** Resolution only counts; no server said what happens to other calls (models). */
  | "resolution-counted"
  /** Resolution is off; no server said what happens to other calls (models). */
  | "resolution-off"
  /** It only counts what it would block, whatever its mode. */
  | "counted"
  /** The servers do not read it at all. */
  | "off"
  /** No server said. */
  | "unknown";

export type PolicyEnforcement = Record<SectionKey, SectionEnforcement>;

function fromLevel(level: PolicyEnforcementLevel | undefined): SectionEnforcement {
  switch (level) {
    case PolicyEnforcementLevel.ENFORCE:
      return "enforced";
    case PolicyEnforcementLevel.AUDIT:
      return "counted";
    case PolicyEnforcementLevel.OFF:
      return "off";
    default:
      return "unknown";
  }
}

/** Every section's state from reliant's answer; all unknown without one. */
export function policyEnforcementOf(res: GetPolicyEnforcementResponse | undefined): PolicyEnforcement {
  const levels = new Map(res?.sections.map((s) => [s.section, s.level]));
  const out = Object.fromEntries(SECTION_KEYS.map((k) => [k, fromLevel(levels.get(k))])) as PolicyEnforcement;
  // Reliant answers for the models its own runs pick. The gateway judges the
  // calls that come from anywhere else, and this answer does not cover it.
  if (out.models === "enforced") out.models = "partly";
  if (out.models === "counted") out.models = "resolution-counted";
  if (out.models === "off") out.models = "resolution-off";
  return out;
}

/** Whether choosing Enforce for the section would block anything. */
export function canEnforce(e: SectionEnforcement): boolean {
  return e === "enforced" || e === "partly";
}

/** The badge: what the rule does now, not what it is set to. */
export function modeBadge(enforceMode: boolean, e: SectionEnforcement): { label: string; variant?: "info" | "warning" } {
  if (!enforceMode) return { label: "Audit only", variant: "info" };
  if (e === "enforced") return { label: "Enforced" };
  if (e === "partly") return { label: "Partly enforced" };
  return e === "unknown" || e === "resolution-counted" || e === "resolution-off" ? { label: "Not confirmed", variant: "warning" } : { label: "Not enforced yet", variant: "warning" };
}

/** What the rule does now, in a sentence or two; null when it simply blocks. */
export function enforcementNote(enforceMode: boolean, e: SectionEnforcement, editable: boolean): string | null {
  if (e === "resolution-counted" || e === "resolution-off") {
    const resolution = e === "resolution-counted"
      ? "When a chat or an automation picks its model, this rule only counts what it would block; it does not block the choice."
      : "When a chat or an automation picks its model, this rule is switched off: it neither blocks nor counts the choice.";
    const note = `${enforceMode ? "Set to Enforce. " : "Audit mode. "}${resolution} Not confirmed for other calls, such as those from your hosted apps: don't rely on this rule to block them.`;
    return !enforceMode && editable ? `${note} You can't choose Enforce until Reliant enforces model selection.` : note;
  }
  if (enforceMode) {
    switch (e) {
      case "enforced":
        return null;
      case "partly":
        return "Refused when a chat or an automation picks its model. Not confirmed for other calls, such as those from your hosted apps: don't rely on this rule to block them.";
      case "counted":
        return "Set to Enforce, but Reliant doesn't enforce this rule yet: nothing is blocked, and what it would block is counted. It starts blocking when Reliant turns enforcement on for this rule.";
      case "off":
        return "Set to Enforce, but this rule is switched off on Reliant's side for now: nothing is blocked or counted.";
      case "unknown":
        return "Set to Enforce, but Reliant couldn't confirm that this rule is enforced. Don't rely on it to block anything.";
    }
  }
  if (e === "off") return "This rule is switched off on Reliant's side for now: nothing is blocked or counted.";
  const audit = "Audit mode: nothing is blocked yet. What this rule would block is counted.";
  if (!editable || canEnforce(e)) return audit;
  return e === "counted" ? `${audit} You can't choose Enforce until Reliant enforces this rule.` : `${audit} You can't choose Enforce because Reliant couldn't confirm that it enforces this rule.`;
}
