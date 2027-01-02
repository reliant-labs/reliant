// Copyright (c) 2025 Reliant Labs

/**
 * Reads an approval's title as the card it is.
 *
 * An approval carries one string, its title. Most are one sentence ("Run
 * deploy?"). An agent's request to turn on or change an automation is a card
 * the server lays out for people (internal/handlers/trigger/activation_card.go):
 *
 *   <one plain sentence: what turning it on does>
 *   <Label>: <value>
 *   ...
 *
 *   Technical details
 *   <technical lines>
 *
 * The server flattens every value to one line, so a value cannot forge a row
 * or the heading. Keep DETAILS_HEADING in step with `cardDetailsHeading`.
 */

import { isStatusNoticeTitle } from "./statusNotice";

export const DETAILS_HEADING = "Technical details";

export interface ApprovalCardRow {
  label: string;
  value: string;
}

export interface ApprovalCard {
  /** The first line: what is being approved, in one sentence. */
  lead: string;
  /** Labelled rows under the lead. */
  rows: ApprovalCardRow[];
  /** Lines under the lead that are not "Label: value" rows. */
  notes: string[];
  /** The technical lines, for a disclosure. Empty when there are none. */
  details: string[];
  /**
   * The approval grants an automation standing power (an activation card).
   * It may be approved in an "Approve all" only once the batch confirmation
   * has shown what it grants (planApprovalBatch).
   */
  grantsPower: boolean;
  /**
   * An activation approval in the plain-text form servers wrote before the
   * card: it has no plain-words account of what it grants, so it is never in
   * an "Approve all" and is decided on its own.
   */
  legacyActivation: boolean;
  /**
   * The activation can approve or deny requests (its capabilities hold
   * approvals:decide). It is never in an "Approve all": the owner decides it
   * on its own, because an automation that decides approvals can decide the
   * ones that gate it.
   */
  decidesApprovals: boolean;
  /**
   * An agent's request that the person connect an integration
   * (propose_connection). It grants nothing by itself: it is approved by
   * making the connection from its card, so it is never in an "Approve all".
   */
  connectionProposal: boolean;
}

const ROW = /^([A-Z][A-Za-z ]{1,40}): (.+)$/;

/**
 * An activation operation's technical line. Every activation approval carries
 * one, in this card's details and in the plain-text title servers wrote
 * before it ("Approval: …\nMachine: …\nOperation: create_trigger_activation"),
 * which pending approvals and an older server still return. Reading either
 * as standing power is the conservative direction: a line that wrongly
 * matches only asks for more reading before an approval is decided.
 */
const ACTIVATION_OPERATION = /^Operation: (create_trigger_activation|update_trigger_activation|enable_trigger)\b/m;

/** A connection proposal's technical line (internal/llm/tools/connection_proposal_tool.go). */
const CONNECTION_PROPOSAL_OPERATION = /^Operation: propose_connection$/m;

/** A secret-use card's technical line (internal/llm/tools/run_with_secrets.go). */
const SECRET_USE_OPERATION = /^Operation: run_with_secrets$/m;

/** The technical "Capabilities: a, b" line carries the exact capability items. */
const DECIDES_APPROVALS = /^Capabilities: (?:.*, )?approvals:decide(?:,|$)/m;

export function parseApprovalCard(title: string): ApprovalCard {
  const separator = `\n\n${DETAILS_HEADING}\n`;
  const at = title.indexOf(separator);
  const body = at >= 0 ? title.slice(0, at) : title;
  const details = at >= 0 ? splitDetailLines(title.slice(at + separator.length)) : [];
  const [lead = "", ...rest] = splitLines(body);
  const rows: ApprovalCardRow[] = [];
  const notes: string[] = [];
  for (const line of rest) {
    const match = at >= 0 ? ROW.exec(line) : null;
    if (match) rows.push({ label: match[1], value: match[2] });
    else notes.push(line);
  }
  const activation = ACTIVATION_OPERATION.test(title);
  const connectionProposal = at >= 0 && CONNECTION_PROPOSAL_OPERATION.test(title.slice(at));
  // A card says what it grants in its lead and rows; without both it is read
  // as the plain-text form, however it is laid out.
  const summarised = at >= 0 && lead !== "" && rows.length > 0;
  return {
    lead,
    rows,
    notes,
    details,
    grantsPower: (at >= 0 && !connectionProposal) || activation,
    legacyActivation: activation && !summarised,
    decidesApprovals: activation && DECIDES_APPROVALS.test(title),
    connectionProposal,
  };
}

function splitLines(text: string): string[] {
  return text
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean);
}

/**
 * Technical lines keep their leading whitespace: a workflow change's diff
 * (internal/llm/tools/workflow_secret_approval.go) is YAML, whose indentation
 * is its structure.
 */
function splitDetailLines(text: string): string[] {
  return text
    .split("\n")
    .map((line) => line.trimEnd())
    .filter((line) => line.trim() !== "");
}

/** Why an approval is left out of "Approve all", shown beside it. */
export const LEGACY_ACTIVATION_REASON =
  "Not in Approve all: this request was raised before approval cards said in plain words what they grant. Read its details and decide it on its own.";

/** Why an activation that can decide approvals is left out of "Approve all", shown beside it. */
export const DECIDES_APPROVALS_REASON =
  "Not in Approve all: this automation can approve or deny requests, so it is decided on its own.";

/** Why a connection proposal is left out of "Approve all", shown beside it. */
/** A secret request is decided by an org owner or admin at control-plane, on its own card. */
export const SECRET_REQUEST_REASON =
  "Not in Approve all: a workflow asks to use a secret. An owner or admin of the organization decides it on its card.";

export const CONNECTION_PROPOSAL_REASON =
  "Not in Approve all: the agent asks you to connect an integration. Connect it from its card, or decline it.";

/** Why a status notice card is left out of "Approve all", shown beside it. */
export const STATUS_NOTICE_REASON = "Not in Approve all: it changes your status page. Read it and decide it on its card.";

/** Why a secret-use card is left out of "Approve all", shown beside it. */
export const SECRET_USE_REASON =
  "Not in Approve all: it runs a command with your stored secrets. Read it and decide it on its own.";

/** Why an approval whose choices differ from the batch's is left out of "Approve all", shown beside it. */
export const OPTIONS_REASON =
  "Not in Approve all: its choices are not the same as the other requests', so pick one for it on its own.";

/**
 * One choice an approval offers in place of plain approve/deny
 * (approval.proto ApprovalOption): an MCP tool's elicitation (Google's
 * ALLOW_ONCE, ALLOW_TOOL_ALWAYS, DENY_ONCE, …) or a Reliant confirmation's
 * Allow once / Don't allow. The chosen value goes back as `action_taken`, on
 * Approve when `denies` is false and on Deny when it is true.
 */
export interface ApprovalChoice {
  value: string;
  label: string;
  description?: string;
  denies: boolean;
}

/** An approval's options split for its card: the allow group and the deny group, each in the server's order. */
export interface ApprovalChoiceGroups<O extends ApprovalChoice = ApprovalChoice> {
  /** Approve's choices; the first is the card's primary button, the rest its menu. */
  allow: O[];
  /** Deny's choices, the card's secondary buttons. */
  deny: O[];
}

/**
 * Splits an approval's options into its allow and deny groups, or null for an
 * approval without options: that one keeps plain Approve / Deny, exactly as
 * before options existed.
 */
export function groupApprovalChoices<O extends ApprovalChoice>(options: readonly O[] | undefined): ApprovalChoiceGroups<O> | null {
  if (!options || options.length === 0) return null;
  return { allow: options.filter((o) => !o.denies), deny: options.filter((o) => o.denies) };
}

/**
 * The value an "Approve all" sends for the approvals with options, or
 * undefined when they have none in common. It is each one's FIRST allow
 * option, and must be the same for all of them: that is also what the server
 * picks for an Approve that names no value (§5.4 of the integration MCP
 * design), so the Approve all button, the ⌘↵ shortcut and the Inbox, which
 * send none, decide them alike. A standing ("always") choice is never first,
 * so it is only ever made on its own card.
 */
export function commonAllowValue(optionSets: readonly (readonly ApprovalChoice[])[]): string | undefined {
  let common: string | undefined;
  for (const options of optionSets) {
    const first = options.find((o) => !o.denies)?.value;
    if (!first || (common !== undefined && first !== common)) return undefined;
    common = first;
  }
  return common;
}

/** How "Approve all" treats a set of pending approvals. */
export interface ApprovalBatchPlan<T> {
  /** Decided by one Approve all / Deny all: routine approvals and activation cards that say what they grant. */
  together: T[];
  /** The activation cards in `together`: the confirmation shows each one's grant summary before anything is approved. */
  grants: T[];
  /** Decided one by one, each with why: they cannot show a grant summary, or their choices differ. */
  apart: { approval: T; reason: string }[];
  /**
   * The option value Approve all sends for the approvals in `together` that
   * carry options (commonAllowValue); undefined when none of them does.
   */
  allowValue?: string;
}

/** The approval offers options in place of plain approve/deny. Tolerates a missing list (a stream-built approval). */
export function hasOptions(approval: { options?: readonly ApprovalChoice[] }): boolean {
  return (approval.options?.length ?? 0) > 0;
}

/**
 * Splits pending approvals for "Approve all". An activation card may be
 * approved with the others, after the confirmation shows what it grants
 * (owner decision on reliant #1988, 2026-11-02). An activation approval in
 * the old plain-text form has nothing to show there, so it stays out, with
 * the reason beside it: approving it in bulk would grant standing power
 * nobody was shown in plain words.
 *
 * An approval with options (an integration tool's elicitation or
 * confirmation) joins Approve all only when every such approval in it shares
 * one allow choice (commonAllowValue), which the plan names as `allowValue`.
 * Otherwise each of them stays out and is decided on its own card, since one
 * Approve all can answer only one value.
 */
export function planApprovalBatch<T extends { title: string; connectionProposal?: unknown; secretRequest?: unknown; secretUse?: unknown; statusNotice?: unknown; options?: readonly ApprovalChoice[] }>(
  approvals: readonly T[],
): ApprovalBatchPlan<T> {
  const plan: ApprovalBatchPlan<T> = { together: [], grants: [], apart: [] };
  const candidates: { approval: T; card: ApprovalCard }[] = [];
  for (const approval of approvals) {
    const card = parseApprovalCard(approval.title);
    if (card.connectionProposal || approval.connectionProposal) {
      plan.apart.push({ approval, reason: CONNECTION_PROPOSAL_REASON });
      continue;
    }
    if (approval.secretRequest) {
      plan.apart.push({ approval, reason: SECRET_REQUEST_REASON });
      continue;
    }
    // The server approves a secret-use card only on its own
    // (ReasonSecretUseApprovedAlone): never offer it in a batch.
    if (approval.secretUse || SECRET_USE_OPERATION.test(approval.title)) {
      plan.apart.push({ approval, reason: SECRET_USE_REASON });
      continue;
    }
    // Approved only with a grant the person asks for on its card.
    if (approval.statusNotice || isStatusNoticeTitle(approval.title)) {
      plan.apart.push({ approval, reason: STATUS_NOTICE_REASON });
      continue;
    }
    if (card.legacyActivation) {
      plan.apart.push({ approval, reason: LEGACY_ACTIVATION_REASON });
      continue;
    }
    if (card.decidesApprovals) {
      plan.apart.push({ approval, reason: DECIDES_APPROVALS_REASON });
      continue;
    }
    candidates.push({ approval, card });
  }
  const optionSets = candidates.filter(({ approval }) => hasOptions(approval)).map(({ approval }) => approval.options ?? []);
  const allowValue = optionSets.length > 0 ? commonAllowValue(optionSets) : undefined;
  for (const { approval, card } of candidates) {
    if (hasOptions(approval) && allowValue === undefined) {
      plan.apart.push({ approval, reason: OPTIONS_REASON });
      continue;
    }
    plan.together.push(approval);
    if (card.grantsPower) plan.grants.push(approval);
  }
  if (allowValue !== undefined) plan.allowValue = allowValue;
  return plan;
}
