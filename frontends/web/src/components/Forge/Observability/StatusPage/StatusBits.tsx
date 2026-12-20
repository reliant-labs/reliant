// Copyright (c) 2026 Reliant Labs

/**
 * The small pieces the Uptime & Status page's views share: a component's
 * state, an incident's step, an update's place in its life, its text, and
 * the preview of exactly what publishing puts on the public page.
 */

import type { ReactNode } from "react";

import Status from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import type { StatusComponentState, StatusIncident } from "@/gen/controlplane/services/status/v1/status_pb";

import { formatWhen } from "../format";
import { COMPONENT_STATES, incidentStatusLabel, incidentTone, paragraphs, PHASE_LABELS, PUBLIC_DELAY, type PublicPreview, type UpdatePhase } from "./statusModel";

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
 * components when this publish makes it public, then the update.
 */
export function PublicPreviewBox({ preview }: { preview: PublicPreview }) {
  return (
    <section aria-label="What goes public" className="space-y-2 rounded-xl border border-border/60 bg-surface-sunken p-3" data-testid="status-public-preview">
      <p className="text-meta text-ink-muted">
        {preview.firstPublish
          ? `Publishing makes this incident public: the status page shows it ${PUBLIC_DELAY}, exactly as below.`
          : `Publishing adds this update to the public status page ${PUBLIC_DELAY}, exactly as below. A published update can't be edited, only hidden.`}
      </p>
      {preview.firstPublish && (
        <div className="space-y-0.5">
          <p className="text-ui font-medium text-ink">{preview.title}</p>
          <p className="text-meta text-ink-muted">
            {preview.impact} impact{preview.components.length > 0 ? ` · ${preview.components.join(", ")}` : ""}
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
