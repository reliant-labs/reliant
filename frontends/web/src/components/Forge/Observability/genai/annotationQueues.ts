// Copyright (c) 2026 Reliant Labs

/**
 * Annotation queues as the review inbox reads them: control-plane's
 * ScoresService queue rpcs (forge docs/proposals/llm-agent-observability.md
 * §6.3). A queue is a list of targets of one environment (a span, a trace or
 * a conversation), a rubric of criteria, and the people who review them. A
 * reviewer takes the next item (NextAnnotationItem, which holds it for them
 * for the queue's lease), judges its target in the GenAI lens, and decides:
 * scored, one human score per criterion valued, or skipped, which leaves the
 * item to the other reviewers (DecideAnnotationItem).
 *
 * No queue rpc carries prompt or completion content: an item names its
 * target by ids, and the lens reads the target's content behind
 * obs:content:read (GenAIMessages), exactly as a trace opened anywhere else.
 *
 * Pure: the wire → view mapping, the rubric's values and their checks, and
 * the sentence each refusal reads as.
 */

import { timestampMs } from "@bufbuild/protobuf/wkt";
import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  AnnotationOutcome,
  ScoreType,
  type AnnotationCriterion,
  type AnnotationItem,
  type AnnotationQueue,
  type AnnotationQueueCounts,
  type AnnotationValueSchema,
} from "@/gen/controlplane/services/scores/v1/scores_pb";
import { hasErrorReason, type ErrorReason } from "@/lib/errorReasons";

import type { ScoreKind } from "./scores";

export interface QueueCounts {
  /** Items no reviewer has scored, held or not. */
  pending: number;
  /** Of pending, the items a reviewer holds now. */
  assigned: number;
  /** Items a reviewer scored. */
  done: number;
  total: number;
}

export interface Criterion {
  name: string;
  kind: ScoreKind;
  /** A categorical criterion's labels. */
  categories: string[];
  /** A numeric criterion's inclusive bounds, when set. */
  min?: number;
  max?: number;
  description: string;
}

export interface ReviewQueue {
  id: string;
  environmentId: string;
  name: string;
  description: string;
  /** Guidance to reviewers, markdown. */
  instructions: string;
  criteria: Criterion[];
  archived: boolean;
  counts: QueueCounts;
}

export interface ReviewTarget {
  traceId: string;
  /** Only with traceId: the one step judged. */
  spanId: string;
  conversationId: string;
}

export interface ReviewItem {
  id: string;
  target: ReviewTarget;
  /** Why it was added ("helpfulness=0.2"), or "". */
  sourceNote: string;
  /** When the caller's hold on it ends. */
  leaseExpiresMs?: number;
}

const KIND_OF: Partial<Record<ScoreType, ScoreKind>> = {
  [ScoreType.NUMERIC]: "numeric",
  [ScoreType.BOOLEAN]: "boolean",
  [ScoreType.CATEGORICAL]: "categorical",
  [ScoreType.TEXT]: "text",
};

const NO_COUNTS: QueueCounts = { pending: 0, assigned: 0, done: 0, total: 0 };

export function toQueueCounts(c: AnnotationQueueCounts | undefined): QueueCounts {
  if (!c) return NO_COUNTS;
  return { pending: Number(c.pending), assigned: Number(c.assigned), done: Number(c.done), total: Number(c.total) };
}

export function toCriterion(c: AnnotationCriterion): Criterion {
  return {
    name: c.scoreName,
    kind: KIND_OF[c.type] ?? "unknown",
    categories: [...c.categories],
    min: c.min,
    max: c.max,
    description: c.description,
  };
}

export function toReviewQueue(q: AnnotationQueue): ReviewQueue {
  return {
    id: q.id,
    environmentId: q.environmentId,
    name: q.name,
    description: q.description,
    instructions: q.instructions,
    criteria: q.criteria.map(toCriterion),
    archived: q.archived,
    counts: toQueueCounts(q.counts),
  };
}

export function toReviewItem(item: AnnotationItem): ReviewItem {
  return {
    id: item.id,
    target: { traceId: item.target?.traceId ?? "", spanId: item.target?.spanId ?? "", conversationId: item.target?.conversationId ?? "" },
    sourceNote: item.sourceNote,
    leaseExpiresMs: item.leaseExpiresAt ? timestampMs(item.leaseExpiresAt) : undefined,
  };
}

// ── The rubric ──────────────────────────────────────────────────────────────

/**
 * What a reviewer entered, by score name, as typed: a numeric criterion's
 * text, "1" or "0" for a boolean, a categorical one's label, a text one's
 * text. "" is not valued.
 */
export type RubricInput = Readonly<Record<string, string>>;

/** The most a text value (and a comment) may hold: the server's bound. */
export const MAX_TEXT = 2048;

export type AnnotationValueInit = MessageInitShape<typeof AnnotationValueSchema>;

export interface RubricCheck {
  /** One value per criterion valued, ready for DecideAnnotationItem. */
  values: AnnotationValueInit[];
  /** Why a criterion's entry is refused, by score name. */
  errors: Record<string, string>;
  /** Why the whole form cannot be submitted, beyond a criterion's error. */
  formError?: string;
}

function boundsText(c: Criterion): string {
  if (c.min !== undefined && c.max !== undefined) return `between ${c.min} and ${c.max}`;
  if (c.min !== undefined) return `at least ${c.min}`;
  if (c.max !== undefined) return `at most ${c.max}`;
  return "a number";
}

/**
 * What was entered for a score name: its own entry only. A score name may be
 * any word, "constructor" or "toString" included, and an inherited property
 * is never an entry.
 */
export function rubricEntry(input: RubricInput, name: string): string {
  return Object.hasOwn(input, name) ? input[name] : "";
}

/** Why a criterion's entry is refused, by score name: own entries only, as rubricEntry. */
export function rubricError(check: RubricCheck | undefined, name: string): string | undefined {
  return check && Object.hasOwn(check.errors, name) ? check.errors[name] : undefined;
}

/** The rubric's values, checked as the server checks them. A criterion left empty is not valued. */
export function checkRubric(criteria: readonly Criterion[], input: RubricInput): RubricCheck {
  const values: AnnotationValueInit[] = [];
  const errors: Record<string, string> = {};
  for (const c of criteria) {
    const raw = rubricEntry(input, c.name).trim();
    if (!raw) continue;
    switch (c.kind) {
      case "numeric": {
        const n = Number(raw);
        if (!Number.isFinite(n) || (c.min !== undefined && n < c.min) || (c.max !== undefined && n > c.max)) {
          errors[c.name] = `Enter ${boundsText(c)}.`;
        } else {
          values.push({ scoreName: c.name, value: n });
        }
        break;
      }
      case "boolean":
        if (raw === "1" || raw === "0") values.push({ scoreName: c.name, value: Number(raw) });
        else errors[c.name] = "Choose yes or no.";
        break;
      case "categorical":
        if (c.categories.includes(raw)) values.push({ scoreName: c.name, label: raw });
        else errors[c.name] = "Choose one of the labels.";
        break;
      case "text":
        if (raw.length > MAX_TEXT) errors[c.name] = `At most ${MAX_TEXT} characters.`;
        else values.push({ scoreName: c.name, text: raw });
        break;
      default:
        // A criterion type this build does not know (a newer server) is never valued.
        break;
    }
  }
  const formError =
    Object.keys(errors).length === 0 && values.length === 0 ? "Score at least one criterion, or skip this item." : undefined;
  return { values, errors, formError };
}

/** The DecideAnnotationItem outcome of a submit and of a skip. */
export const SCORED = AnnotationOutcome.SCORED;
export const SKIPPED = AnnotationOutcome.SKIPPED;

// ── Refusals ────────────────────────────────────────────────────────────────

/**
 * The reasons the queue rpcs refuse with (control-plane
 * internal/handlers/scores/annotation.go), each read as a plain sentence.
 *
 *   queue   the queue is closed to this reviewer: back to the inbox.
 *   item    this item is not theirs to decide: take the next one.
 *   form    they scored it already: submitting again revises, skipping is refused.
 */
export const REVIEW_REFUSALS = {
  not_a_reviewer: { scope: "queue", message: "You aren't a reviewer of this queue. Its manager can add you." },
  reviewer_only: { scope: "queue", message: "Reviewing is a person's judgment: an API token or other machine credential can't take or decide items. Sign in as yourself to review." },
  queue_archived: { scope: "queue", message: "This queue is archived: it takes no more reviews." },
  item_held: { scope: "item", message: "Another reviewer holds this item now." },
  item_decided: { scope: "item", message: "Another reviewer has already scored this item." },
  item_scored_by_you: { scope: "form", message: "You've already scored this item. Submit again to revise your scores; a scored item can't be skipped." },
} as const satisfies Partial<Record<ErrorReason, { scope: "queue" | "item" | "form"; message: string }>>;

export type ReviewRefusalReason = keyof typeof REVIEW_REFUSALS;

const REFUSAL_REASONS = Object.keys(REVIEW_REFUSALS) as ReviewRefusalReason[];

export interface ReviewRefusal {
  reason: ReviewRefusalReason;
  scope: "queue" | "item" | "form";
  message: string;
}

/** The refusal an rpc failure is, when it is one of the queue's; null for any other failure. */
export function reviewRefusalOf(error: unknown): ReviewRefusal | null {
  const reason = REFUSAL_REASONS.find((r) => hasErrorReason(error, r));
  if (!reason) return null;
  return { reason, ...REVIEW_REFUSALS[reason] };
}

/** "3 of 10 done · 7 left". */
export function progressText(c: QueueCounts): string {
  return `${c.done} of ${c.total} done · ${c.pending} left`;
}
