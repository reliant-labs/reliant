// Copyright (c) 2026 Reliant Labs

/**
 * The daily brief (`builtin://daily-brief`) as the person controls it: one
 * schedule trigger of their own that runs the workflow, with its time, time
 * zone, model and sources in the trigger's definition. No brief service and
 * no brief table: Settings › Daily brief writes a TriggerService trigger, and
 * editing or forking the workflow is the workflow editor's job. The default
 * brief (onboarding's, and the one the server turns on once for people who
 * onboarded before it was on by default) is the server's: ChooseDailyBrief,
 * internal/handlers/trigger/daily_brief.go. Pausing or deleting the trigger
 * records that the person turned the brief off, and the server never turns
 * it back on.
 *
 * A personal trigger, not the workflow's declared `daily` activation, because
 * a declared trigger's schedule is the workflow's (weekdays 08:00 UTC): only
 * a trigger with its own schedule source can carry the person's time and zone.
 * An activation made from Automations is still recognised and can be paused
 * here; its time is the workflow's.
 *
 * Kept pure so what the card sends is pinned by tests.
 */

import type { Connection, Integration } from "@/hooks/connection-queries";
import type { Trigger, TriggerDefinitionInput, TriggerSchedule } from "@/hooks/trigger-model";

export const BRIEF_WORKFLOW = "builtin://daily-brief";

/** The name of the trigger Settings and the server create. */
export const BRIEF_TRIGGER_NAME = "Daily brief";

/** The declared trigger's prompt (daily-brief.yaml `triggers[0].prompt`). */
export const BRIEF_PROMPT = "Write my daily brief.";

/** A workflow `model` input's value: a tier tag, or one model. */
export type BriefModel = { tags: string[] } | { id: string };

/** The workflow's own default (daily-brief.yaml `inputs.model`). */
export const DEFAULT_BRIEF_MODEL: BriefModel = { tags: ["flagship"] };

/** The tier tags a person can pick for the brief, strongest first. */
export const BRIEF_MODEL_TAGS = ["powerful", "flagship", "moderate", "fast", "cheap"] as const;

export type BriefSectionId = "work" | "cloud" | "prs" | "email" | "calendar";

export interface BriefSection {
  id: BriefSectionId;
  label: string;
  description: string;
  /** The integration whose connection the section reads through; none for Reliant's own runs. */
  integration?: string;
}

/** daily-brief.yaml `inputs.sections`, in its order. */
export const BRIEF_SECTIONS: readonly BriefSection[] = [
  { id: "work", label: "Your Reliant runs", description: "Questions and approvals waiting on you, and runs that failed or are stuck" },
  {
    id: "cloud",
    label: "Reliant Cloud",
    description: "Errors, alerts and releases of your forge projects",
    integration: "reliant_cloud",
  },
  { id: "prs", label: "Pull requests", description: "Your open pull requests and reviews asked of you", integration: "github" },
  { id: "email", label: "Email", description: "Unread mail of the last day", integration: "gmail" },
  { id: "calendar", label: "Calendar", description: "The next 24 hours", integration: "google_calendar" },
];

/** The workflow's default sources (daily-brief.yaml `inputs.sections.default`). */
export const DEFAULT_BRIEF_SECTIONS: readonly BriefSectionId[] = ["work", "cloud", "prs", "email", "calendar"];

/**
 * Whether a brief can read through an integration: "connected" when the
 * person has a working connection of their own, "delegated" when this
 * deployment provides it with no connection to make (hosted GitHub through the
 * Reliant GitHub App, Reliant Cloud: an available `delegated` method, as
 * ConnectionPicker's connectionPickerState reads it), "reauth" when every
 * connection of their own needs signing in again, else "none".
 */
export function briefConnectionState(
  connections: readonly Connection[],
  integrationId: string,
  integration?: Pick<Integration, "methods">,
): "connected" | "delegated" | "reauth" | "none" {
  const mine = connections.filter((c) => c.ownerKind === "user" && c.integrationId === integrationId && c.status !== "revoked");
  if (mine.some((c) => c.status !== "needs_reauth")) return "connected";
  if (integration?.methods.some((m) => m.kind === "delegated" && m.available)) return "delegated";
  return mine.length > 0 ? "reauth" : "none";
}

export type BriefDays = "weekdays" | "daily";

export interface BriefTime {
  /** "HH:MM", 24-hour. */
  time: string;
  days: BriefDays;
  /** IANA zone. */
  timezone: string;
}

export const DEFAULT_BRIEF_TIME = "08:00";

/** The browser's zone, else UTC. */
export function localTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

export function defaultBriefTime(timezone = localTimezone()): BriefTime {
  return { time: DEFAULT_BRIEF_TIME, days: "weekdays", timezone };
}

const TIME_RE = /^([01]\d|2[0-3]):([0-5]\d)$/;

/** The one cron line a brief time fires on. */
export function briefCron({ time, days }: Pick<BriefTime, "time" | "days">): string {
  const match = TIME_RE.exec(time);
  if (!match) throw new Error(`"${time}" is not a time (HH:MM)`);
  const [, hour, minute] = match;
  return `${Number(minute)} ${Number(hour)} * * ${days === "weekdays" ? "1-5" : "*"}`;
}

/**
 * The brief time a schedule says, or undefined when it is one this card
 * cannot edit (several lines, an interval, other days): it was changed in
 * Automations, and stays as it is.
 */
export function briefTimeOf(schedule: TriggerSchedule | undefined): BriefTime | undefined {
  if (!schedule || schedule.interval || schedule.cron.length !== 1) return undefined;
  const match = /^(\d{1,2}) (\d{1,2}) \* \* (1-5|\*)$/.exec(schedule.cron[0].trim());
  if (!match) return undefined;
  const minute = Number(match[1]);
  const hour = Number(match[2]);
  if (minute > 59 || hour > 23) return undefined;
  return {
    time: `${String(hour).padStart(2, "0")}:${String(minute).padStart(2, "0")}`,
    days: match[3] === "1-5" ? "weekdays" : "daily",
    timezone: schedule.timezone || "UTC",
  };
}

/** Whether a trigger runs the brief: the built-in, or (a fork) the trigger this card named. */
export function isBriefTrigger(trigger: Pick<Trigger, "workflow" | "name">): boolean {
  return trigger.workflow === BRIEF_WORKFLOW || trigger.name === BRIEF_TRIGGER_NAME;
}

/**
 * The person's brief trigger: their own schedule trigger before an
 * activation of the declared one, and an enabled one before a paused one.
 */
export function findBriefTrigger(triggers: readonly Trigger[] | undefined): Trigger | undefined {
  const rank = (t: Trigger) => (t.source.kind === "activation" ? 2 : 0) + (t.enabled ? 0 : 1);
  return [...(triggers ?? [])]
    .filter((t) => isBriefTrigger(t) && (t.source.kind === "schedule" || t.source.kind === "activation"))
    .sort((a, b) => rank(a) - rank(b))[0];
}

/** The model a trigger runs the brief with: its `model` param, else the workflow's default. */
export function briefModelOf(params: Record<string, unknown> | undefined): BriefModel {
  const value = params?.model;
  if (value && typeof value === "object") {
    const tags = (value as { tags?: unknown }).tags;
    if (Array.isArray(tags) && typeof tags[0] === "string") return { tags: [tags[0]] };
    const id = (value as { id?: unknown }).id;
    if (typeof id === "string" && id) return { id };
  }
  if (typeof value === "string" && value) return { id: value };
  return DEFAULT_BRIEF_MODEL;
}

/** The sources a trigger reads: its `sections` param, else the workflow's default. */
export function briefSectionsOf(params: Record<string, unknown> | undefined): BriefSectionId[] {
  const value = params?.sections;
  if (!Array.isArray(value)) return [...DEFAULT_BRIEF_SECTIONS];
  const known = new Set<string>(BRIEF_SECTIONS.map((s) => s.id));
  return value.filter((s): s is BriefSectionId => typeof s === "string" && known.has(s));
}

/** A `model` param: absent for the workflow's default, so the workflow keeps owning it. */
export function withBriefModel(params: Record<string, unknown>, model: BriefModel): Record<string, unknown> {
  const next = { ...params };
  if ("tags" in model && model.tags[0] === "flagship") delete next.model;
  else next.model = model;
  return next;
}

/**
 * A `sections` param, in the workflow's order. A stored section this card
 * does not know (one a newer workflow added) is kept after them, never
 * dropped by a save.
 */
export function withBriefSections(params: Record<string, unknown>, sections: readonly BriefSectionId[]): Record<string, unknown> {
  const chosen = new Set(sections);
  const known = new Set<string>(BRIEF_SECTIONS.map((s) => s.id));
  const unknown = Array.isArray(params.sections)
    ? params.sections.filter((s): s is string => typeof s === "string" && !known.has(s))
    : [];
  return { ...params, sections: [...BRIEF_SECTIONS.map((s) => s.id).filter((id) => chosen.has(id)), ...unknown] };
}

/**
 * A new brief trigger: the person's own schedule, no machine (the brief reads
 * integrations and Reliant's runs on Reliant's servers), every run on the
 * person's own billing like any chat.
 */
export function newBriefDefinition(input: {
  projectId: string;
  time: BriefTime;
  params?: Record<string, unknown>;
}): TriggerDefinitionInput {
  return {
    name: BRIEF_TRIGGER_NAME,
    projectId: input.projectId,
    enabled: true,
    workflow: BRIEF_WORKFLOW,
    presets: {},
    params: { ...(input.params ?? {}) },
    message: BRIEF_PROMPT,
    daemonId: "",
    noMachine: true,
    notifyOnComplete: false,
    source: {
      kind: "schedule",
      schedule: { cron: [briefCron(input.time)], timezone: input.time.timezone, overlap: "skip" },
    },
  };
}

/** A stored brief trigger's definition at a new time (UpdateTrigger replaces the whole row). */
export function withBriefTime(definition: TriggerDefinitionInput, time: BriefTime): TriggerDefinitionInput {
  const current = definition.source.kind === "schedule" ? definition.source.schedule : undefined;
  return {
    ...definition,
    source: {
      kind: "schedule",
      schedule: {
        overlap: "skip",
        ...current,
        cron: [briefCron(time)],
        interval: undefined,
        timezone: time.timezone,
      },
    },
  };
}
