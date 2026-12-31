// Copyright (c) 2026 Reliant Labs

/**
 * What the servers do with each policy section today, and the words the
 * Policies page says it in. A section blocks something only when its own mode
 * is Enforce AND the platform's switch for it is too; the switch is the
 * servers' to report, so a rule that starts being enforced needs no change
 * here. Two servers answer, each for what it applies: reliant
 * (OrgPolicyImpactService.GetPolicyEnforcement) and the Reliant gateway
 * (GetOrgPolicyResponse.enforcement). A section no server answers for is
 * "unknown", which is never shown as enforced. Pure: no React, no requests.
 */

import { OrgPolicyEnforcement, type OrgPolicySectionEnforcement } from "@/gen/controlplane/services/org_policy/v1/org_policy_pb";
import { PolicyEnforcementLevel, type GetPolicyEnforcementResponse } from "@/gen/reliant/v1/org_policy_impact_pb";

import { SECTION_KEYS, type SectionKey } from "./policyDocument";

/** One server's answer for one section. */
type Answer =
  /** A rule set to Enforce blocks. */
  | "enforced"
  /** It only counts what it would block, whatever its mode. */
  | "counted"
  /** The server does not read it at all. */
  | "off"
  /** The server did not say. */
  | "unknown";

export type SectionEnforcement =
  | Answer
  /** Models: it blocks where a chat or an automation picks its model. For other calls the gateway did not say, only counts, or reads nothing. */
  | "partly"
  | "partly-counted"
  | "partly-off"
  /** Models: it only counts, or reads nothing, where a chat or an automation picks its model; the gateway did not say what happens to other calls. */
  | "resolution-counted"
  | "resolution-off";

export type PolicyEnforcement = Record<SectionKey, SectionEnforcement>;

const RELIANT_ANSWER: Record<PolicyEnforcementLevel, Answer> = {
  [PolicyEnforcementLevel.UNSPECIFIED]: "unknown",
  [PolicyEnforcementLevel.OFF]: "off",
  [PolicyEnforcementLevel.AUDIT]: "counted",
  [PolicyEnforcementLevel.ENFORCE]: "enforced",
};

const GATEWAY_ANSWER: Record<OrgPolicyEnforcement, Answer> = {
  [OrgPolicyEnforcement.UNSPECIFIED]: "unknown",
  [OrgPolicyEnforcement.OFF]: "off",
  [OrgPolicyEnforcement.AUDIT]: "counted",
  [OrgPolicyEnforcement.ENFORCE]: "enforced",
};

/**
 * Models are checked twice: by reliant where a run picks its model, and by the
 * gateway on every call that reaches it, a run's included. So the gateway
 * alone can enforce the whole rule, and reliant alone only part of it. While
 * the gateway does not answer, nothing is said about the calls only it sees.
 */
function modelsState(reliant: Answer, gateway: Answer): SectionEnforcement {
  if (gateway === "enforced") return "enforced";
  if (reliant === "enforced") return gateway === "unknown" ? "partly" : `partly-${gateway}`;
  if (reliant === "unknown") return "unknown";
  if (gateway === "unknown") return `resolution-${reliant}`;
  return reliant === "off" && gateway === "off" ? "off" : "counted";
}

/** Every section's state from the two answers; unknown where neither answers. */
export function policyEnforcementOf(
  reliant: GetPolicyEnforcementResponse | undefined,
  gateway: readonly OrgPolicySectionEnforcement[] | undefined,
): PolicyEnforcement {
  // A level newer than this page is not in the tables: unknown.
  const fromReliant = new Map(reliant?.sections.map((s) => [s.section, RELIANT_ANSWER[s.level] ?? "unknown"]));
  const fromGateway = new Map(gateway?.map((s) => [s.section, GATEWAY_ANSWER[s.enforcement] ?? "unknown"]));
  const state = (key: SectionKey): SectionEnforcement => {
    if (key === "models") return modelsState(fromReliant.get(key) ?? "unknown", fromGateway.get(key) ?? "unknown");
    if (key === "spend") return fromGateway.get(key) ?? "unknown";
    return fromReliant.get(key) ?? "unknown";
  };
  return Object.fromEntries(SECTION_KEYS.map((k) => [k, state(k)])) as PolicyEnforcement;
}

function isPartly(e: SectionEnforcement): boolean {
  return e === "partly" || e === "partly-counted" || e === "partly-off";
}

/** Whether choosing Enforce for the section would block anything. */
export function canEnforce(e: SectionEnforcement): boolean {
  return e === "enforced" || isPartly(e);
}

/** The badge: what the rule does now, not what it is set to. */
export function modeBadge(enforceMode: boolean, e: SectionEnforcement): { label: string; variant?: "info" | "warning" } {
  if (!enforceMode) return { label: "Audit only", variant: "info" };
  if (e === "enforced") return { label: "Enforced" };
  if (isPartly(e)) return { label: "Partly enforced" };
  return e === "unknown" || e === "resolution-counted" || e === "resolution-off" ? { label: "Not confirmed", variant: "warning" } : { label: "Not enforced yet", variant: "warning" };
}

/** What the rule does now, in a sentence or two; null when it simply blocks. */
export function enforcementNote(enforceMode: boolean, e: SectionEnforcement, editable: boolean): string | null {
  if (e === "resolution-counted" || e === "resolution-off") {
    const resolution =
      e === "resolution-counted"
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
      case "partly-counted":
        return "Refused when a chat or an automation picks its model. Other calls, such as those from your hosted apps, are only counted for now, not refused.";
      case "partly-off":
        return "Refused when a chat or an automation picks its model. Other calls, such as those from your hosted apps, aren't checked for now.";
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
