// Copyright (c) 2025 Reliant Labs

/**
 * The Feature flags & experiments page's words and arithmetic, pure. A flag is
 * a Forge Change (ChangesService); the reader sees "flag". What a change's mode is
 * called, who gets it in a phrase, percentages in basis points, what
 * moved between two revisions (the conflict notice), and whether a saved
 * revision reached the environment's apps (deliveryStateOf).
 */

import type { Change, ChangeDeclaration, ChangeDeliveryTarget, ChangeReadoutArm, ChangeMode, ChangeSplitArm, ChangesDeliveryStatus, ChangeUnit } from "@/services/controlPlane/changes/changesTypes";

/** The four answers to "Who gets it?", in the page's words. */
export type WhoGetsIt = "off" | "everyone" | "some" | "compare";

export const WHO_GETS_IT: { value: WhoGetsIt; label: string; hint: string }[] = [
  { value: "off", label: "Off", hint: "Everyone gets the default." },
  { value: "everyone", label: "On", hint: "Everyone gets the version you pick, without a deploy." },
  { value: "some", label: "Percentage", hint: "A stable share of your users gets it. Raising the share only adds people." },
  { value: "compare", label: "Compare versions", hint: "A random split, measured against one success metric, so you can tell which version works better." },
];

export const UNIT_LABELS: Record<ChangeUnit, { label: string; hint: string }> = {
  user: { label: "Users", hint: "Each signed-in user keeps the same answer on every device." },
  account: { label: "Accounts", hint: "Everyone in one account (organization) gets the same answer." },
  visitor: { label: "Visitors", hint: "An anonymous visitor keeps the same answer in their browser." },
};

export const MODE_LABELS: Record<ChangeMode, string> = {
  off: "Off",
  preview: "Preview only",
  everyone: "On",
  rollout: "Percentage",
  experiment: "Comparing",
};

/**
 * Nobody gets anything but the default and no run is open. A preview list with
 * no one on it (what ending a run leaves behind) is off to the reader.
 */
export function isOff(change: Pick<Change, "mode" | "preview" | "currentRun">): boolean {
  return !change.currentRun && (change.mode === "off" || (change.mode === "preview" && change.preview.length === 0));
}

type Declared = Pick<ChangeDeclaration, "type" | "defaultVariant" | "variants"> | null;

export const boolValueOf = (declaration: Declared, variant: string) => (declaration?.type === "bool" ? declaration.variants.find((v) => v.name === variant)?.valueJson : undefined);

/** A bool flag whose code default is true: stopping it leaves it on, so "off" is the wrong word for it. */
export const defaultsOn = (declaration: Declared) => !!declaration && boolValueOf(declaration, declaration.defaultVariant) === "true";

/** The stopped state, and the action that gets there: everyone gets the code's default. */
export const offLabel = (declaration: Declared) => (defaultsOn(declaration) ? "Default (on)" : MODE_LABELS.off);
export const stopLabel = (declaration: Declared) => (defaultsOn(declaration) ? "Return to default" : "Turn off");

/** A flag's state in a word: what people get. A rollout says its share. */
export function stateLabel(change: Pick<Change, "mode" | "percentBp" | "preview" | "currentRun" | "everyoneVariant" | "declaration">): string {
  if (isOff(change)) return offLabel(change.declaration);
  if (change.mode === "everyone" && boolValueOf(change.declaration, change.everyoneVariant) === "false") return MODE_LABELS.off;
  return change.mode === "rollout" ? `${formatBp(change.percentBp)}%` : MODE_LABELS[change.mode];
}

/**
 * Which "Who gets it?" answer a change opens on: what is live, and for one
 * that is not running, "compare" only when a comparison was prepared (it has
 * a success metric). A plain flag that is off opens on Off.
 */
export function whoGetsItOf(change: Pick<Change, "mode" | "currentRun" | "metric">): WhoGetsIt {
  if (change.mode === "everyone") return "everyone";
  if (change.mode === "rollout") return "some";
  if (change.mode === "experiment") return "compare";
  if (change.currentRun?.kind === "rollout") return "some";
  return change.currentRun || change.metric ? "compare" : "off";
}

/** Basis points as a percentage string: 2500 → "25", 50 → "0.5". */
export function formatBp(bp: number): string {
  return String(Math.round(bp) / 100);
}

/** A percentage the reader typed, as basis points; null when it is not a number from 0 to 100. */
export function parsePercent(text: string): number | null {
  const trimmed = text.trim().replace(/%$/, "");
  if (trimmed === "") return null;
  const value = Number(trimmed);
  if (!Number.isFinite(value) || value < 0 || value > 100) return null;
  return Math.round(value * 100);
}

/** Active runs keep their targeting settings even when the next draft changes. */
function deliveryTargeting(change: Change): Pick<Change, "unit" | "audience"> {
  return (change.mode === "rollout" || change.mode === "experiment") && change.currentRun ? change.currentRun : change;
}

/**
 * The version that means "on" for a plain switch: a bool flag with two
 * versions whose default is false. "" for anything else, where the reader
 * picks the version by name.
 */
export function onVariantOf(declaration: Pick<ChangeDeclaration, "type" | "defaultVariant" | "variants"> | null): string {
  if (!declaration || declaration.type !== "bool" || declaration.variants.length !== 2) return "";
  const fallback = declaration.variants.find((v) => v.name === declaration.defaultVariant);
  const other = declaration.variants.find((v) => v.name !== declaration.defaultVariant);
  return fallback?.valueJson === "false" && other?.valueJson === "true" ? other.name : "";
}

/** `count` preview entries, named for what they are: the list holds whatever the delivered unit is. */
function previewPhrase(change: Change, count: number): string {
  const byAccount = (change.currentRun?.unit ?? change.unit) === "account";
  const one = byAccount ? "organization" : "teammate";
  return count === 1 ? `1 ${one} previews it` : `${count} ${one}s preview it`;
}

/** Who gets the change right now, in a phrase. */
export function deliveryPhrase(change: Change): string {
  const { unit, audience } = deliveryTargeting(change);
  const units = `${audience ? "eligible " : ""}${unit}s`;
  switch (change.mode) {
    case "off":
      return "Everyone gets the default";
    case "preview":
      if (change.preview.length === 0) return "Everyone gets the default";
      return previewPhrase(change, change.preview.length);
    case "everyone":
      return `Everyone gets ${change.everyoneVariant || "the new version"}`;
    case "rollout":
      return `${formatBp(change.percentBp)}% of ${units} get ${change.rolloutVariant || "the new version"}`;
    case "experiment":
      return `${formatBp(change.percentBp)}% of ${units} are in the comparison`;
  }
}

/**
 * A variant's value as a reader reads it: a JSON string without its quotes
 * (`"Free shipping"` → Free shipping), anything else as declared.
 */
export function variantValueText(valueJson: string): string {
  try {
    const value: unknown = JSON.parse(valueJson);
    return typeof value === "string" ? value : valueJson;
  } catch {
    return valueJson;
  }
}

/**
 * Whether a declaration's values say more than its variant names: false when
 * every value is its own name (a string change whose variants are ids, like
 * `deploy: deploy`), so the Versions table can leave the column out.
 */
export function valuesWorthShowing(declaration: Pick<ChangeDeclaration, "variants">): boolean {
  return declaration.variants.some((v) => variantValueText(v.valueJson) !== v.name);
}

/**
 * Who gets one variant right now, as short phrases ("Everyone", "25% of
 * users", "2 teammates preview it"); empty when nobody does. The default
 * variant is what everyone the mode does not reach gets, so it reads
 * "Everyone else" beside a rollout, an experiment or a preview list.
 * At full enrollment, excluded callers and callers without a unit ID still
 * fall back to it.
 */
export function variantAudience(change: Change, variant: string): string[] {
  const defaultVariant = change.declaration?.defaultVariant ?? change.currentRun?.defaultVariant ?? "";
  const { unit, audience } = deliveryTargeting(change);
  const units = `${audience ? "eligible " : ""}${unit}s`;
  const defaultAudience = change.percentBp < 10000 ? "Everyone else" : audience ? "Excluded callers or callers without a unit ID" : "Callers without a unit ID";
  const out: string[] = [];
  // Previews hold under every mode but off.
  const previewing = change.mode === "off" ? 0 : change.preview.filter((entry) => entry.variant === variant).length;
  // Whether some teammate previews a version other than `variant`, so "everyone" means everyone else.
  const othersPreview = change.mode !== "off" && change.preview.some((entry) => entry.variant !== variant);
  switch (change.mode) {
    case "off":
      if (variant === defaultVariant) out.push("Everyone");
      break;
    case "everyone":
      if (variant === change.everyoneVariant) out.push(othersPreview ? "Everyone else" : "Everyone");
      break;
    case "preview":
      if (variant === defaultVariant) out.push(othersPreview ? "Everyone else" : "Everyone");
      break;
    case "rollout":
      if (variant === change.rolloutVariant) out.push(`${formatBp(change.percentBp)}% of ${units}`);
      if (variant === defaultVariant) out.push(defaultAudience);
      break;
    case "experiment": {
      const split = change.currentRun?.split.length ? change.currentRun.split : change.split;
      const arm = split.find((a) => a.variant === variant);
      if (arm && arm.weightBp > 0) out.push(`${formatBp(arm.weightBp)}% of the comparison`);
      if (variant === defaultVariant) out.push(defaultAudience);
      break;
    }
  }
  if (previewing > 0) out.push(previewPhrase(change, previewing));
  return out;
}

/**
 * The span the versions' interval bars share: their intervals with a margin,
 * not 0 to the highest rate, so two close rates (33% and 37%) are two bars
 * apart rather than two slivers at the same spot. Shared, so the bars still
 * compare.
 */
export function rateScale(arms: readonly Pick<ChangeReadoutArm, "ciLow" | "ciHigh" | "windowComplete">[]): { lo: number; hi: number } {
  const counted = arms.filter((arm) => arm.windowComplete > 0);
  if (counted.length === 0) return { lo: 0, hi: 1 };
  const low = Math.min(...counted.map((arm) => arm.ciLow));
  const high = Math.max(...counted.map((arm) => arm.ciHigh));
  const pad = Math.max((high - low) * 0.25, 0.005);
  return { lo: Math.max(0, low - pad), hi: Math.min(1, high + pad) };
}

/** How long ago `since` was, coarsely: "12m", "5h", "3d". */
export function ageOf(since: Date | null, now: number = Date.now()): string {
  if (!since) return "";
  const minutes = Math.max(0, Math.floor((now - since.getTime()) / 60_000));
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  if (hours < 48) return `${hours}h`;
  return `${Math.floor(hours / 24)}d`;
}

/** `since` as "12m ago", or "just now" inside the first minute. */
export function agoOf(since: Date | null, now: number = Date.now()): string {
  if (!since) return "";
  const age = ageOf(since, now);
  return age === "0m" ? "just now" : `${age} ago`;
}

/**
 * Whether a change's saved revision reached the environment's apps, from
 * GetChangesDeliveryStatus read AFTER the page saw that revision (its query
 * is keyed by the change's revision, hooks/changes-queries.ts), so the
 * snapshot revision it names covers it.
 *
 *   saved       the revision is saved; nothing yet says where it went (the
 *               status is loading, failed, or the control plane can't say)
 *   no-targets  the environment has no hosted apps the platform writes to
 *   waiting     some target still has an older snapshot than the one the
 *               environment renders now
 *   delivered   every target has the environment's current snapshot written
 *               to it (the CDN origin, the ConfigMap): `at` is the latest
 *               write. A page applies it on its next load; a pod after the
 *               ConfigMap sync plus the SDK's re-read. Not "seen".
 *
 * The server's `current` flag compares each target's ETag with the
 * ENVIRONMENT's current snapshot, never the change's own revision.
 * A later edit to another change in the environment moves it
 * on, so "waiting" can outlast this change's own delivery: it says only that
 * the environment's latest changes are not everywhere yet.
 */
export type ChangeDeliveryState =
  | { kind: "saved" }
  | { kind: "no-targets" }
  | { kind: "waiting"; delivered: number; targets: number }
  | { kind: "delivered"; targets: number; at: Date | null };

/** Whether one target has the environment's current snapshot. */
export function targetDelivered(target: ChangeDeliveryTarget): boolean {
  return target.current;
}

export function deliveryStateOf(status: ChangesDeliveryStatus | undefined): ChangeDeliveryState {
  if (!status) return { kind: "saved" };
  const targets = status.targets.length;
  if (targets === 0) return { kind: "no-targets" };
  const reached = status.targets.filter((target) => targetDelivered(target));
  if (reached.length < targets) return { kind: "waiting", delivered: reached.length, targets };
  const at = reached.reduce<Date | null>((latest, target) => (target.deliveredAt && (!latest || target.deliveredAt > latest) ? target.deliveredAt : latest), null);
  return { kind: "delivered", targets, at };
}

/** An even split across the declared variants (the remainder goes to the first), in basis points. */
export function evenSplit(variants: string[]): ChangeSplitArm[] {
  if (variants.length === 0) return [];
  const share = Math.floor(10000 / variants.length);
  return variants.map((variant, i) => ({ variant, weightBp: i === 0 ? 10000 - share * (variants.length - 1) : share }));
}

export function splitTotal(split: ChangeSplitArm[]): number {
  return split.reduce((sum, arm) => sum + arm.weightBp, 0);
}

/** A change key the server accepts: lowercase, starts with a letter, at most 64. */
export const CHANGE_KEY = /^[a-z][a-z0-9_.-]{0,63}$/;

/**
 * What moved between the revision the reader had and the one the server
 * holds now, as plain lines for the conflict notice. Fields the reader
 * cannot act on (timestamps, who) are left out.
 */
export function changedFields(before: Change, after: Change): string[] {
  const lines: string[] = [];
  if (before.mode !== after.mode) lines.push(`State: ${MODE_LABELS[before.mode]} → ${MODE_LABELS[after.mode]}`);
  if (before.percentBp !== after.percentBp) lines.push(`Percentage: ${formatBp(before.percentBp)}% → ${formatBp(after.percentBp)}%`);
  if (before.unit !== after.unit) lines.push(`Percentage of: ${UNIT_LABELS[before.unit].label} → ${UNIT_LABELS[after.unit].label}`);
  const audience = (c: Change) => (c.audience ? `${c.audience.attribute} is ${c.audience.in.join(", ")}` : "everyone");
  if (audience(before) !== audience(after)) lines.push(`Eligible: ${audience(before)} → ${audience(after)}`);
  const split = (c: Change) => c.split.map((a) => `${a.variant} ${formatBp(a.weightBp)}%`).join(" / ") || "none";
  if (split(before) !== split(after)) lines.push(`Split: ${split(before)} → ${split(after)}`);
  if ((before.metric?.event ?? "") !== (after.metric?.event ?? "")) lines.push(`Success metric: ${before.metric?.event || "none"} → ${after.metric?.event || "none"}`);
  if (before.preview.length !== after.preview.length) lines.push(`Preview list: ${before.preview.length} → ${after.preview.length} people`);
  if ((before.currentRun?.id ?? "") !== (after.currentRun?.id ?? "")) lines.push(after.currentRun ? `A new run started (${after.currentRun.id})` : "The run ended");
  if (before.description !== after.description) lines.push("Description edited");
  if (lines.length === 0) lines.push(`Revision ${before.revision} → ${after.revision}`);
  return lines;
}

const isRecord = (value: unknown): value is Record<string, unknown> => typeof value === "object" && value !== null && !Array.isArray(value);

/**
 * One side of a diff as words. The stored shapes (a split's arms, a preview
 * list, a metric, an audience: changedelivery's JSON) read as the page says
 * them elsewhere, never as a JSON blob; anything else falls back to JSON.
 */
export function diffValueText(field: string, value: unknown): string {
  if (value === undefined || value === null || value === "") return "none";
  if (field === "percent_bp" && typeof value === "number") return `${formatBp(value)}%`;
  if (field === "mode" && typeof value === "string") return MODE_LABELS[value as ChangeMode] ?? value;
  if (field === "unit" && typeof value === "string") return UNIT_LABELS[value as ChangeUnit]?.label ?? value;
  if (typeof value === "boolean") return value ? "yes" : "no";
  if (Array.isArray(value)) {
    if (value.length === 0) return "none";
    if (field === "preview") return value.length === 1 ? "1 person" : `${value.length} people`;
    if (field === "split" && value.every((arm) => isRecord(arm) && typeof arm.variant === "string")) {
      return value.map((arm) => `${arm.variant} ${formatBp(Number(arm.weight_bp ?? arm.weightBp ?? 0))}%`).join(" / ");
    }
  }
  if (isRecord(value)) {
    if (field === "metric" && typeof value.event === "string") {
      const where = value.prop ? ` where ${value.prop} = ${value.prop_value ?? ""}` : "";
      return `${value.event}${where}${value.window_hours ? ` within ${value.window_hours}h` : ""}`;
    }
    if (field === "audience" && typeof value.attribute === "string" && Array.isArray(value.in)) return `${value.attribute} is ${value.in.join(", ")}`;
  }
  return typeof value === "string" ? value : JSON.stringify(value);
}

/** Why the platform turned a flag off by itself (the stop_undeclared event's `cause`). */
function causeText(cause: Record<string, unknown>): string {
  const release = typeof cause.release_version === "string" && cause.release_version ? `release ${cause.release_version}` : "the promoted release";
  const variants = Array.isArray(cause.undeclared_variants) ? cause.undeclared_variants.join(", ") : "";
  if (cause.reason !== "release_undeclared") return String(cause.reason ?? "unknown");
  if (cause.key_undeclared === true || !variants) return `${release} doesn't declare this flag`;
  return `${release} doesn't declare ${variants}`;
}

/**
 * One entry of an audit event's diff. Most are a field's before and after;
 * `reason` (what a person or Autopilot typed when stopping) and `cause` (why
 * the platform stopped it) are notes with neither.
 */
export function diffEntryOf(field: string, entry: unknown): { note: string } | { from: string; to: string } {
  if (field === "reason" && typeof entry === "string") return { note: entry };
  if (field === "cause" && isRecord(entry)) return { note: causeText(entry) };
  const change = isRecord(entry) ? entry : {};
  return { from: diffValueText(field, change.from), to: diffValueText(field, change.to) };
}
