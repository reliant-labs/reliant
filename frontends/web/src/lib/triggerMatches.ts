// Copyright (c) 2025 Reliant Labs

/**
 * A trigger's match preview (TriggerService.PreviewTriggerMatches) in the
 * words the trigger editor and the events view show: for each recent event,
 * whether it would start a run and, when not, which step stopped it — and,
 * for a stored trigger, what the trigger actually did when it received it.
 *
 * The server judges with the live intake's own code; this only renders.
 * Pure: no React, no RPCs.
 */

import {
  TriggerEventOutcome,
  TriggerMatchStage,
  type PreviewTriggerMatchesResponse,
  type TriggerMatch,
} from "@/gen/reliant/v1/trigger_pb";
import { eventFromProto, type TriggerEvent } from "@/hooks/trigger-model";

/** What a delivery of the event would do. */
export type MatchFate = "starts" | "skipped" | "failed" | "not-delivered";

export interface TriggerMatchView {
  deliveryId: string;
  /** The event type, e.g. "release.health_verdict". */
  event: string;
  occurredAt: string;
  attributes: Record<string, string>;
  fate: MatchFate;
  /** The step that decided it, in words ("Filter", "Environment"); "" when it starts a run. */
  stage: string;
  reason: string;
  /** What the event is about (an issue's title, a release's version), when its payload says. */
  subject?: string;
  /** For a stored trigger: what it recorded when it received this event. */
  recorded?: TriggerEvent;
}

export interface MatchPreviewView {
  events: TriggerMatchView[];
  matched: number;
  complete: boolean;
  filterProblems: string[];
  unavailable: string;
  note: string;
}

function fateOf(m: TriggerMatch): MatchFate {
  switch (m.outcome) {
    case TriggerEventOutcome.LAUNCHED:
      return "starts";
    case TriggerEventOutcome.SKIPPED:
      return "skipped";
    case TriggerEventOutcome.FAILED:
      return "failed";
    default:
      return "not-delivered";
  }
}

/** The step a stage names, as the editor labels it. */
export function stageLabel(stage: TriggerMatchStage): string {
  switch (stage) {
    case TriggerMatchStage.TYPE:
      return "Event type";
    case TriggerMatchStage.MATCH:
      return "Only when";
    case TriggerMatchStage.SCOPE:
      return "Workflow input";
    case TriggerMatchStage.SENDER:
      return "Sender";
    case TriggerMatchStage.DEFINITION:
      return "Workflow";
    case TriggerMatchStage.SETUP:
      return "Setup";
    case TriggerMatchStage.ORIGIN:
      return "Caused by an automation";
    case TriggerMatchStage.FILTER:
      return "Filter";
    default:
      return "";
  }
}

/** What an event is about, from its payload: a platform event's subject label. */
function subjectOf(m: TriggerMatch): string | undefined {
  const payload = m.payload as { data?: { subject?: { label?: unknown }; title?: unknown } } | undefined;
  const label = payload?.data?.subject?.label ?? payload?.data?.title;
  return typeof label === "string" && label.trim() ? label : undefined;
}

export function matchFromProto(m: TriggerMatch): TriggerMatchView {
  return {
    deliveryId: m.deliveryId,
    event: m.event,
    occurredAt: m.occurredAt,
    attributes: { ...m.attributes },
    fate: fateOf(m),
    stage: stageLabel(m.stage),
    reason: m.reason,
    subject: subjectOf(m),
    recorded: m.recorded ? eventFromProto(m.recorded) : undefined,
  };
}

export function matchPreviewFromProto(resp: PreviewTriggerMatchesResponse): MatchPreviewView {
  return {
    events: resp.events.map(matchFromProto),
    matched: resp.matched,
    complete: resp.complete,
    filterProblems: [...resp.filterProblems],
    unavailable: resp.unavailable,
    note: resp.note,
  };
}

/**
 * The preview's headline: "Matches 12 of the last 50 events", or of every
 * event there is when fewer were kept.
 */
export function matchSummary(view: Pick<MatchPreviewView, "events" | "matched" | "complete" | "unavailable">): string {
  if (view.unavailable) return "No preview";
  const n = view.events.length;
  if (n === 0) return "No recent events of these types";
  const of = view.complete ? `${n === 1 ? "the only event" : `all ${n} events`} kept` : `the last ${n} events`;
  return `Matches ${view.matched} of ${of}`;
}

/** The label of a fate, as a row says it. */
export function fateLabel(fate: MatchFate): string {
  switch (fate) {
    case "starts":
      return "Would start a run";
    case "skipped":
      return "Skipped";
    case "failed":
      return "Couldn't start";
    case "not-delivered":
      return "Not delivered";
  }
}
