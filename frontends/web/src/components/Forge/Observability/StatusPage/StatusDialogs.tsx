// Copyright (c) 2026 Reliant Labs

/**
 * The Uptime & Status page's forms, one Modal each:
 *
 *   OpenIncidentDialog  CreateStatusIncident: a draft incident and its first
 *                       update. Nothing is public until a person publishes.
 *   UpdateDialog        DraftStatusUpdate: a new update, an edit of a draft
 *                       (update_id), or the resolution (status RESOLVED).
 *   PublishDialog       PublishStatusUpdate, optionally with the text edited,
 *                       beside a preview of exactly what goes public.
 *   HideDialog          HideStatusUpdate: a published update off the page,
 *                       with a reason; it stays in the ledger.
 *
 * Every write of an incident names the revision of the incident the dialog
 * was given at the moment it submits, so after a revision conflict (the page
 * refetches) a second submit carries the current one. A failure is said in
 * the dialog, beside what the person wrote, which stays.
 */

import { useEffect, useId, useMemo, useState } from "react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import {
  StatusIncidentImpact,
  StatusIncidentStatus,
  type StatusIncident,
  type StatusPageComponent,
  type StatusUpdate,
} from "@/gen/controlplane/services/status/v1/status_pb";
import { useStatusWrite } from "@/hooks/status-queries";

import { FIELD, segmentTone, SEGMENTED } from "../../controlStyles";
import { FieldRow, FormError, PublicPreviewBox } from "./StatusBits";
import {
  BODY_MAX,
  FIRST_STEPS,
  HIDE_REASON_MAX,
  IMPACT_HINTS,
  IMPACT_LABELS,
  IMPACTS,
  isResolved,
  publicPreview,
  STATUS_HINTS,
  STATUS_LABELS,
  STATUS_STEPS,
  TITLE_MAX,
} from "./statusModel";

const TEXTAREA = `${FIELD} h-auto w-full py-1.5`;

function StepSelect({ id, value, steps, onChange }: { id: string; value: StatusIncidentStatus; steps: readonly StatusIncidentStatus[]; onChange: (step: StatusIncidentStatus) => void }) {
  return (
    <select id={id} value={value} onChange={(event) => onChange(Number(event.target.value) as StatusIncidentStatus)} className={`${FIELD} w-full`}>
      {steps.map((step) => (
        <option key={step} value={step}>
          {STATUS_LABELS[step]}
        </option>
      ))}
    </select>
  );
}

// ── Open incident ───────────────────────────────────────────────────────────

export interface OpenIncidentDialogProps {
  open: boolean;
  onClose: () => void;
  environmentId: string;
  components: readonly StatusPageComponent[];
  onOpened: (incident: StatusIncident) => void;
}

export function OpenIncidentDialog({ open, onClose, environmentId, components, onOpened }: OpenIncidentDialogProps) {
  const id = useId();
  const write = useStatusWrite();
  const [title, setTitle] = useState("");
  const [impact, setImpact] = useState<StatusIncidentImpact>(StatusIncidentImpact.MAJOR);
  const [picked, setPicked] = useState<string[]>([]);
  const [step, setStep] = useState<StatusIncidentStatus>(StatusIncidentStatus.INVESTIGATING);
  const [body, setBody] = useState("");

  useEffect(() => {
    if (!open) return;
    setTitle("");
    setImpact(StatusIncidentImpact.MAJOR);
    setPicked([]);
    setStep(StatusIncidentStatus.INVESTIGATING);
    setBody("");
    write.clearError();
    // Reset once per opening; `write` is stable for the dialog's life.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const canSubmit = title.trim() !== "" && picked.length > 0 && body.trim() !== "" && !write.pending;
  const submit = async () => {
    const res = await write.run((calls) =>
      calls.createStatusIncident({ environmentId, title: title.trim(), impact, componentIds: picked, status: step, body: body.trim() })
    );
    if (res?.incident) onOpened(res.incident);
  };
  const toggle = (componentId: string) => setPicked((current) => (current.includes(componentId) ? current.filter((c) => c !== componentId) : [...current, componentId]));

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Open incident"
      description="This drafts the incident and its first update. Nothing is public until a person publishes that update."
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => void submit()} disabled={!canSubmit} loading={write.pending} data-testid="status-open-submit">
            Save draft
          </Button>
        </>
      }
    >
      <form
        className="space-y-4"
        onSubmit={(event) => {
          event.preventDefault();
          if (canSubmit) void submit();
        }}
      >
        <FieldRow id={`${id}-title`} label="Title" hint="What your users notice, in their words: “Checkout is failing for some people”.">
          <input
            id={`${id}-title`}
            value={title}
            onChange={(event) => setTitle(event.target.value)}
            maxLength={TITLE_MAX}
            autoComplete="off"
            className={`${FIELD} w-full`}
            data-testid="status-open-title"
          />
        </FieldRow>

        <fieldset className="space-y-1.5">
          <legend className="text-ui font-medium text-ink">Impact</legend>
          <div className={SEGMENTED} role="radiogroup" aria-label="Impact">
            {IMPACTS.map((option) => (
              <button
                key={option}
                type="button"
                role="radio"
                aria-checked={impact === option}
                onClick={() => setImpact(option)}
                className={`rounded-md px-3 py-1 text-sm ${segmentTone(impact === option)}`}
              >
                {IMPACT_LABELS[option]}
              </button>
            ))}
          </div>
          <p className="text-meta text-ink-muted">{IMPACT_HINTS[impact as (typeof IMPACTS)[number]]}</p>
        </fieldset>

        <fieldset className="space-y-1.5">
          <legend className="text-ui font-medium text-ink">Affected components</legend>
          <div className="space-y-1" data-testid="status-open-components">
            {components.map((component) => (
              <label key={component.id} className="flex items-center gap-2 text-ui text-ink">
                <input type="checkbox" checked={picked.includes(component.id)} onChange={() => toggle(component.id)} className="h-4 w-4 rounded border-border-strong" />
                {component.name}
                {component.description && <span className="text-meta text-ink-muted">{component.description}</span>}
              </label>
            ))}
          </div>
          <p className="text-meta text-ink-muted">The components your status page declares. Pick at least one.</p>
        </fieldset>

        <FieldRow id={`${id}-step`} label="First update" hint={STATUS_HINTS[step]}>
          <StepSelect id={`${id}-step`} value={step} steps={FIRST_STEPS} onChange={setStep} />
        </FieldRow>

        <FieldRow id={`${id}-body`} label="What to tell your users" hint="Plain text; a blank line starts a paragraph.">
          <textarea
            id={`${id}-body`}
            value={body}
            onChange={(event) => setBody(event.target.value)}
            rows={4}
            maxLength={BODY_MAX}
            className={TEXTAREA}
            data-testid="status-open-body"
          />
        </FieldRow>

        <FormError message={write.error} />
      </form>
    </Modal>
  );
}

// ── Draft / edit / resolve ──────────────────────────────────────────────────

export type UpdateDialogMode = { kind: "new" } | { kind: "resolve" } | { kind: "edit"; update: StatusUpdate };

export interface UpdateDialogProps {
  mode: UpdateDialogMode | null;
  onClose: () => void;
  incident: StatusIncident;
  onSaved: (incident: StatusIncident) => void;
}

export function UpdateDialog({ mode, onClose, incident, onSaved }: UpdateDialogProps) {
  const id = useId();
  const write = useStatusWrite();
  // A resolved incident takes only closing notes (RESOLVED); resolving drafts the RESOLVED update.
  const fixed = mode?.kind === "resolve" || isResolved(incident);
  const [step, setStep] = useState<StatusIncidentStatus>(StatusIncidentStatus.INVESTIGATING);
  const [body, setBody] = useState("");

  useEffect(() => {
    if (!mode) return;
    write.clearError();
    if (mode.kind === "edit") {
      setStep(mode.update.status);
      setBody(mode.update.body);
      return;
    }
    setStep(fixed ? StatusIncidentStatus.RESOLVED : incident.status === StatusIncidentStatus.UNSPECIFIED ? StatusIncidentStatus.INVESTIGATING : incident.status);
    setBody("");
    // Reset once per opening.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode]);

  const title = mode?.kind === "edit" ? "Edit draft" : mode?.kind === "resolve" ? "Resolve incident" : isResolved(incident) ? "Add a closing note" : "Draft an update";
  const description =
    mode?.kind === "resolve"
      ? "This drafts the resolution. The incident resolves when a person publishes it."
      : "This saves a draft. Nothing is public until a person publishes it.";
  const canSubmit = body.trim() !== "" && !write.pending;
  const submit = async () => {
    const res = await write.run((calls) =>
      calls.draftStatusUpdate({
        incidentId: incident.id,
        expectedRevision: incident.revision,
        updateId: mode?.kind === "edit" ? mode.update.id : "",
        status: fixed && mode?.kind !== "edit" ? StatusIncidentStatus.RESOLVED : step,
        body: body.trim(),
      })
    );
    if (res?.incident) onSaved(res.incident);
  };

  return (
    <Modal
      open={!!mode}
      onClose={onClose}
      title={title}
      description={description}
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => void submit()} disabled={!canSubmit} loading={write.pending} data-testid="status-update-submit">
            Save draft
          </Button>
        </>
      }
    >
      <form
        className="space-y-4"
        onSubmit={(event) => {
          event.preventDefault();
          if (canSubmit) void submit();
        }}
      >
        {fixed && mode?.kind !== "edit" ? (
          <p className="text-meta text-ink-muted">{STATUS_HINTS[StatusIncidentStatus.RESOLVED]}</p>
        ) : (
          <FieldRow id={`${id}-step`} label="Status" hint={STATUS_HINTS[step]}>
            <StepSelect id={`${id}-step`} value={step} steps={isResolved(incident) ? [StatusIncidentStatus.RESOLVED] : STATUS_STEPS} onChange={setStep} />
          </FieldRow>
        )}
        <FieldRow id={`${id}-body`} label="What to tell your users" hint="Plain text; a blank line starts a paragraph.">
          <textarea
            id={`${id}-body`}
            value={body}
            onChange={(event) => setBody(event.target.value)}
            rows={5}
            maxLength={BODY_MAX}
            className={TEXTAREA}
            data-testid="status-update-body"
          />
        </FieldRow>
        <FormError message={write.error} />
      </form>
    </Modal>
  );
}

// ── Publish ─────────────────────────────────────────────────────────────────

export interface PublishDialogProps {
  update: StatusUpdate | null;
  onClose: () => void;
  incident: StatusIncident;
  components: readonly StatusPageComponent[];
  onPublished: (incident: StatusIncident) => void;
}

export function PublishDialog({ update, onClose, incident, components, onPublished }: PublishDialogProps) {
  const id = useId();
  const write = useStatusWrite();
  const [body, setBody] = useState("");

  useEffect(() => {
    if (!update) return;
    setBody(update.body);
    write.clearError();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [update]);

  const preview = useMemo(() => (update ? publicPreview(incident, update, body, components) : null), [incident, update, body, components]);
  if (!update || !preview) return null;
  const edited = body.trim() !== update.body.trim();
  const canSubmit = body.trim() !== "" && !write.pending;
  const submit = async () => {
    const res = await write.run((calls) =>
      calls.publishStatusUpdate({
        incidentId: incident.id,
        expectedRevision: incident.revision,
        updateId: update.id,
        // Unset publishes the draft as written; the person's edit replaces it.
        ...(edited ? { body: body.trim() } : {}),
      })
    );
    if (res?.incident) onPublished(res.incident);
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={update.status === StatusIncidentStatus.RESOLVED ? "Publish the resolution" : "Publish update"}
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => void submit()} disabled={!canSubmit} loading={write.pending} data-testid="status-publish-submit">
            Publish to status page
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <FieldRow id={`${id}-body`} label={`${STATUS_LABELS[update.status]}: the text`} hint="Edit it before it goes out if you need to; the draft keeps what was written.">
          <textarea id={`${id}-body`} value={body} onChange={(event) => setBody(event.target.value)} rows={5} maxLength={BODY_MAX} className={TEXTAREA} data-testid="status-publish-body" />
        </FieldRow>
        <PublicPreviewBox preview={preview} />
        <FormError message={write.error} />
      </div>
    </Modal>
  );
}

// ── Hide ────────────────────────────────────────────────────────────────────

export interface HideDialogProps {
  update: StatusUpdate | null;
  onClose: () => void;
  incident: StatusIncident;
  onHidden: (incident: StatusIncident) => void;
}

export function HideDialog({ update, onClose, incident, onHidden }: HideDialogProps) {
  const id = useId();
  const write = useStatusWrite();
  const [reason, setReason] = useState("");

  useEffect(() => {
    if (!update) return;
    setReason("");
    write.clearError();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [update]);

  const canSubmit = reason.trim() !== "" && !write.pending;
  const submit = async () => {
    if (!update) return;
    const res = await write.run((calls) => calls.hideStatusUpdate({ incidentId: incident.id, expectedRevision: incident.revision, updateId: update.id, reason: reason.trim() }));
    if (res?.incident) onHidden(res.incident);
  };

  return (
    <Modal
      open={!!update}
      onClose={onClose}
      title="Hide update from the status page"
      description="It leaves the public page within about a minute and stays here, marked hidden, with your reason. To correct it, publish a new update."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="danger" onClick={() => void submit()} disabled={!canSubmit} loading={write.pending} data-testid="status-hide-submit">
            Hide update
          </Button>
        </>
      }
    >
      <form
        className="space-y-4"
        onSubmit={(event) => {
          event.preventDefault();
          if (canSubmit) void submit();
        }}
      >
        <FieldRow id={`${id}-reason`} label="Why" hint="Kept with the update, for your team: a mistake, a leaked secret.">
          <textarea
            id={`${id}-reason`}
            value={reason}
            onChange={(event) => setReason(event.target.value)}
            rows={2}
            maxLength={HIDE_REASON_MAX}
            className={TEXTAREA}
            data-testid="status-hide-reason"
          />
        </FieldRow>
        <FormError message={write.error} />
      </form>
    </Modal>
  );
}
