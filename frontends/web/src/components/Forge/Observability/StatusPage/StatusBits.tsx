// Copyright (c) 2026 Reliant Labs

/**
 * The small pieces the Uptime & Status page's views share: a component's
 * state, an incident's or a maintenance window's step, an update (its place
 * in its life, its text, what the reader may do with it), and the preview of
 * exactly what publishing puts on the public page.
 */

import type { ReactNode } from "react";
import { Bot, User } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Status from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import type { StatusComponentState, StatusIncident, StatusMaintenance, StatusUpdate } from "@/gen/controlplane/services/status/v1/status_pb";

import { formatWhen } from "../format";
import { IF_MADE_PUBLIC, PRIVATE_PAGE_NOTE, usePageSeenOutside } from "./pageAudience";
import {
  authorLabel,
  COMPONENT_STATES,
  incidentStatusLabel,
  incidentTone,
  MAINTENANCE_LABELS,
  maintenanceTone,
  paragraphs,
  PHASE_LABELS,
  PUBLIC_DELAY,
  tsMs,
  updatePhase,
  updateStepLabel,
  type PublicPreview,
  type UpdatePhase,
} from "./statusModel";

export function ComponentStateLabel({ state, testId }: { state: StatusComponentState; testId?: string }) {
  const { label, tone } = COMPONENT_STATES[state];
  return (
    <span data-testid={testId}>
      <Status tone={tone} label={label} />
    </span>
  );
}

export function IncidentStep({ incident }: { incident: StatusIncident }) {
  return <Status tone={incidentTone(incident)} label={incidentStatusLabel(incident)} />;
}

/** A window's step, from the clock (the server's read), with "Draft" beside it until a person publishes it. */
export function MaintenanceStep({ maintenance }: { maintenance: StatusMaintenance }) {
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <Status tone={maintenanceTone(maintenance)} label={MAINTENANCE_LABELS[maintenance.status]} />
      {!maintenance.publishedAt && <Tag className="border-dashed">Draft</Tag>}
    </span>
  );
}

/** An update's place in its life: a draft is waiting on a person, hidden and discarded are kept but not shown publicly. */
export function PhaseTag({ phase }: { phase: UpdatePhase }) {
  if (phase === "published") return <Status tone="success" label={PHASE_LABELS.published} size="sm" />;
  return (
    <Tag tone={phase === "hidden" ? "warning" : "neutral"} className={phase === "draft" ? "border-dashed" : undefined}>
      {PHASE_LABELS[phase]}
    </Tag>
  );
}

/** Plain text as paragraphs: a blank line starts one. Never rendered as HTML. */
export function UpdateBody({ body, muted }: { body: string; muted?: boolean }) {
  return (
    <div className={`space-y-2 text-ui ${muted ? "text-ink-muted" : "text-ink"}`}>
      {paragraphs(body).map((paragraph, index) => (
        <p key={index} className="whitespace-pre-wrap break-words">
          {paragraph}
        </p>
      ))}
    </div>
  );
}

export function When({ ms, label }: { ms: number | null; label?: string }) {
  if (ms === null) return null;
  return (
    <time dateTime={new Date(ms).toISOString()} className="text-meta text-ink-muted" title={new Date(ms).toLocaleString()}>
      {label ? `${label} ` : ""}
      {formatWhen(ms)}
    </time>
  );
}

/**
 * Exactly what publishing puts on the public page, drawn plainly (the public
 * page's own look is the status site's): the incident's title, impact and
 * components when this publish makes it public, then the update. While the
 * page itself is private (pageAudience.ts) it says nobody outside sees it,
 * and never "within about a minute".
 */
export function PublicPreviewBox({ preview }: { preview: PublicPreview }) {
  const outside = usePageSeenOutside();
  const noun = preview.kind === "maintenance" ? "maintenance window" : "incident";
  return (
    <section aria-label={outside ? "What goes public" : "What the status page will show"} className="space-y-2 rounded-xl border border-border/60 bg-surface-sunken p-3" data-testid="status-public-preview">
      <p className="text-meta text-ink-muted">
        {outside
          ? preview.firstPublish
            ? `Publishing makes this ${noun} public: the status page shows it ${PUBLIC_DELAY}, exactly as below.`
            : `Publishing adds this update to the public status page ${PUBLIC_DELAY}, exactly as below. A published update can't be edited, only hidden.`
          : preview.firstPublish
            ? `Publishing puts this ${noun} on the status page, exactly as below. The page is private, so only your organization sees it. ${IF_MADE_PUBLIC}`
            : `Publishing adds this update to the status page, exactly as below. The page is private, so only your organization sees it. ${IF_MADE_PUBLIC} A published update can't be edited, only hidden.`}
      </p>
      {preview.firstPublish && (
        <div className="space-y-0.5">
          <p className="text-ui font-medium text-ink">{preview.title}</p>
          <p className="text-meta text-ink-muted">
            {preview.detail}
            {preview.components.length > 0 ? ` · ${preview.components.join(", ")}` : ""}
          </p>
        </div>
      )}
      <div className="space-y-1">
        <p className="text-ui font-medium text-ink">{preview.status}</p>
        {preview.paragraphs.length > 0 ? (
          preview.paragraphs.map((paragraph, index) => (
            <p key={index} className="whitespace-pre-wrap break-words text-ui text-ink">
              {paragraph}
            </p>
          ))
        ) : (
          <p className="text-ui text-ink-muted">(no text)</p>
        )}
      </div>
    </section>
  );
}

/** A labelled form row. */
export function FieldRow({ id, label, hint, children }: { id: string; label: ReactNode; hint?: ReactNode; children: ReactNode }) {
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-ui font-medium text-ink">
        {label}
      </label>
      {children}
      {hint && <p className="text-meta text-ink-muted">{hint}</p>}
    </div>
  );
}

export function FormError({ message }: { message: string | null }) {
  if (!message) return null;
  return (
    <p role="alert" className="text-meta text-danger-ink" data-testid="status-write-error">
      {message}
    </p>
  );
}

export interface UpdateRowProps {
  update: StatusUpdate;
  canDraft: boolean;
  canPublish: boolean;
  locked: boolean;
  lockTitle?: string;
  onEdit: () => void;
  onDiscard: () => void;
  onPublish: () => void;
  onHide: () => void;
}

/** One update of an incident or a window: its step, its place in its life, who wrote it, its text, and what the reader may do with it. */
export function UpdateRow({ update, canDraft, canPublish, locked, lockTitle, onEdit, onDiscard, onPublish, onHide }: UpdateRowProps) {
  const phase = updatePhase(update);
  const author = authorLabel(update);
  const AuthorIcon = update.authorKind === "agent" ? Bot : User;
  const quiet = phase === "discarded" || phase === "hidden";
  return (
    <li
      className={`rounded-xl border p-3 ${phase === "draft" ? "border-dashed border-border-strong" : "border-border"} ${quiet ? "bg-surface-sunken" : "bg-surface"}`}
      data-testid={`status-update-${update.id}`}
      data-phase={phase}
    >
      <div className="flex flex-wrap items-center gap-2">
        <span className={`text-ui font-medium ${quiet ? "text-ink-muted" : "text-ink"}`}>{updateStepLabel(update)}</span>
        <PhaseTag phase={phase} />
        <span className="inline-flex items-center gap-1 text-meta text-ink-muted" data-testid="status-update-author">
          <AuthorIcon className="h-3 w-3" aria-hidden="true" />
          {author.kind} · {author.who}
        </span>
        <When ms={tsMs(update.publishedAt) ?? tsMs(update.updatedAt) ?? tsMs(update.createdAt)} />
      </div>
      <div className={`mt-2 ${phase === "discarded" ? "line-through decoration-ink-muted/60" : ""}`}>
        <UpdateBody body={update.body} muted={quiet} />
      </div>
      {phase === "hidden" && (
        <p className="mt-2 text-meta text-warning-ink" data-testid="status-update-hidden-reason">
          Hidden from the public page by {update.hiddenBy || "a person"}: {update.hiddenReason}
        </p>
      )}
      {phase === "discarded" && <p className="mt-2 text-meta text-ink-muted">Discarded{update.discardedBy ? ` by ${update.discardedBy}` : ""}; never published.</p>}
      {(phase === "draft" || phase === "published") && (canDraft || canPublish) && (
        <div className="mt-3 flex flex-wrap gap-2">
          {phase === "draft" && canPublish && (
            <Button variant="primary" size="sm" disabled={locked} title={lockTitle} onClick={onPublish} data-testid="status-publish">
              Publish…
            </Button>
          )}
          {phase === "draft" && canDraft && (
            <>
              <Button variant="ghost" size="sm" disabled={locked} title={lockTitle} onClick={onEdit} data-testid="status-edit-draft">
                Edit
              </Button>
              <Button variant="ghost" size="sm" disabled={locked} title={lockTitle} onClick={onDiscard} data-testid="status-discard">
                Discard
              </Button>
            </>
          )}
          {phase === "published" && canPublish && (
            <Button variant="ghost" size="sm" disabled={locked} title={lockTitle} onClick={onHide} data-testid="status-hide">
              Hide…
            </Button>
          )}
        </div>
      )}
    </li>
  );
}
