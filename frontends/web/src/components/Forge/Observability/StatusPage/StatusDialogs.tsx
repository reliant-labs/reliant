// Copyright (c) 2026 Reliant Labs

/**
 * The Uptime & Status page's forms, one Modal each:
 *
 *   OpenIncidentDialog  CreateStatusIncident: a draft incident and its first
 *                       update. Nothing is public until a person publishes.
 *   UpdateDialog        DraftStatusUpdate: a new update, an edit of a draft
 *                       (update_id), or the resolution (status RESOLVED); of
 *                       an incident, or of a maintenance window (its steps).
 *   PublishDialog       PublishStatusUpdate, beside a preview of exactly what
 *                       goes public. It always sends the previewed text, and
 *                       follows the draft as the incident now holds it: when
 *                       someone else changed it (a conflict refetches), the
 *                       dialog shows the current draft and asks again.
 *   HideDialog          HideStatusUpdate: a published update off the page,
 *                       with a reason; it stays in the ledger.
 *
 * The last three serve an incident and a maintenance window alike: their
 * `subject` is either, and each write names it (subjectRef: incident_id or
 * maintenance_id, and its revision). The window's own forms (schedule, edit)
 * are MaintenanceDialogs.tsx.
 *
 * Every write names the revision of the subject the dialog was given at the
 * moment it submits, so after a revision conflict (the page refetches) a
 * second submit carries the current one. A failure is said in the dialog,
 * beside what the person wrote, which stays.
 */

import { useEffect, useId, useMemo, useState } from "react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import {
  StatusIncidentImpact,
  StatusIncidentStatus,
  StatusMaintenanceStatus,
  StatusUpdateState,
  type StatusIncident,
  type StatusMaintenance,
  type StatusPageComponent,
  type StatusUpdate,
} from "@/gen/controlplane/services/status/v1/status_pb";
import { useStatusWrite } from "@/hooks/status-queries";

import { FIELD, segmentTone, SEGMENTED } from "../../controlStyles";
import { audienceWords, usePageSeenOutside } from "./pageAudience";
import { FieldRow, FormError, PublicPreviewBox } from "./StatusBits";
import {
  BODY_MAX,
  FIRST_STEPS,
  formatWindow,
  HIDE_REASON_MAX,
  IMPACT_HINTS,
  IMPACT_LABELS,
  IMPACTS,
  isMaintenance,
  isResolved,
  MAINTENANCE_HINTS,
  MAINTENANCE_LABELS,
  MAINTENANCE_STEPS,
  publicPreview,
  STATUS_HINTS,
  STATUS_LABELS,
  STATUS_STEPS,
  subjectRef,
  TITLE_MAX,
  tsMs,
  updateStep,
  updateStepLabel,
  type StatusSubject,
} from "./statusModel";

export const TEXTAREA = `${FIELD} h-auto w-full py-1.5`;

function StepSelect<S extends number>({ id, value, steps, labels, onChange }: { id: string; value: S; steps: readonly S[]; labels: Record<S, string>; onChange: (step: S) => void }) {
  return (
    <select id={id} value={value} onChange={(event) => onChange(Number(event.target.value) as S)} className={`${FIELD} w-full`}>
      {steps.map((step) => (
        <option key={step} value={step}>
          {labels[step]}
        </option>
      ))}
    </select>
  );
}

/** A write's answer for `subject`: the incident, or the window. */
function answerFor<T extends StatusSubject>(subject: T, res: { incident?: StatusIncident; maintenance?: StatusMaintenance } | null): T | undefined {
  if (!res) return undefined;
  return (isMaintenance(subject) ? res.maintenance : res.incident) as T | undefined;
}

const writeSubject = (subject: StatusSubject) => (isMaintenance(subject) ? "maintenance" : "incident");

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
          <StepSelect id={`${id}-step`} value={step} steps={FIRST_STEPS} labels={STATUS_LABELS} onChange={setStep} />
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

export interface UpdateDialogProps<T extends StatusSubject> {
  mode: UpdateDialogMode | null;
  onClose: () => void;
  /** The incident or the maintenance window the update is of. */
  subject: T;
  onSaved: (subject: T) => void;
}

/** The step a new update of a window starts at: where the window is now (never CANCELLED). */
function windowStep(maintenance: StatusMaintenance): StatusMaintenanceStatus {
  return (MAINTENANCE_STEPS as readonly StatusMaintenanceStatus[]).includes(maintenance.status) ? maintenance.status : StatusMaintenanceStatus.SCHEDULED;
}

export function UpdateDialog<T extends StatusSubject>({ mode, onClose, subject, onSaved }: UpdateDialogProps<T>) {
  const id = useId();
  const maintenance = isMaintenance(subject);
  const write = useStatusWrite(writeSubject(subject));
  // A resolved incident takes only closing notes (RESOLVED); resolving drafts the RESOLVED update.
  const fixed = !isMaintenance(subject) && (mode?.kind === "resolve" || isResolved(subject));
  const [step, setStep] = useState<number>(StatusIncidentStatus.INVESTIGATING);
  const [body, setBody] = useState("");

  useEffect(() => {
    if (!mode) return;
    write.clearError();
    if (mode.kind === "edit") {
      setStep(updateStep(mode.update));
      setBody(mode.update.body);
      return;
    }
    if (isMaintenance(subject)) setStep(windowStep(subject));
    else setStep(fixed ? StatusIncidentStatus.RESOLVED : subject.status === StatusIncidentStatus.UNSPECIFIED ? StatusIncidentStatus.INVESTIGATING : subject.status);
    setBody("");
    // Reset once per opening.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode]);

  const title = mode?.kind === "edit" ? "Edit draft" : mode?.kind === "resolve" ? "Resolve incident" : fixed ? "Add a closing note" : "Draft an update";
  const description =
    mode?.kind === "resolve"
      ? "This drafts the resolution. The incident resolves when a person publishes it."
      : "This saves a draft. Nothing is public until a person publishes it.";
  const canSubmit = body.trim() !== "" && !write.pending;
  const submit = async () => {
    const updateId = mode?.kind === "edit" ? mode.update.id : "";
    const res = await write.run((calls) =>
      calls.draftStatusUpdate(
        isMaintenance(subject)
          ? { ...subjectRef(subject), updateId, maintenanceStatus: step as StatusMaintenanceStatus, body: body.trim() }
          : { ...subjectRef(subject), updateId, status: fixed && mode?.kind !== "edit" ? StatusIncidentStatus.RESOLVED : (step as StatusIncidentStatus), body: body.trim() }
      )
    );
    const next = answerFor(subject, res);
    if (next) onSaved(next);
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
        {maintenance ? (
          <FieldRow id={`${id}-step`} label="Status" hint={MAINTENANCE_HINTS[step as StatusMaintenanceStatus]}>
            <StepSelect id={`${id}-step`} value={step as StatusMaintenanceStatus} steps={MAINTENANCE_STEPS} labels={MAINTENANCE_LABELS} onChange={setStep} />
          </FieldRow>
        ) : fixed && mode?.kind !== "edit" ? (
          <p className="text-meta text-ink-muted">{STATUS_HINTS[StatusIncidentStatus.RESOLVED]}</p>
        ) : (
          <FieldRow id={`${id}-step`} label="Status" hint={STATUS_HINTS[step as StatusIncidentStatus]}>
            <StepSelect
              id={`${id}-step`}
              value={step as StatusIncidentStatus}
              steps={!isMaintenance(subject) && isResolved(subject) ? [StatusIncidentStatus.RESOLVED] : STATUS_STEPS}
              labels={STATUS_LABELS}
              onChange={setStep}
            />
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

export interface PublishDialogProps<T extends StatusSubject> {
  update: StatusUpdate | null;
  onClose: () => void;
  /** The incident or the maintenance window the update is of. */
  subject: T;
  components: readonly StatusPageComponent[];
  onPublished: (subject: T) => void;
}

export function PublishDialog<T extends StatusSubject>({ update: opened, onClose, subject, components, onPublished }: PublishDialogProps<T>) {
  const id = useId();
  const write = useStatusWrite(writeSubject(subject));
  const [body, setBody] = useState("");
  // The draft as the person last saw it: what the preview showed when they chose to publish.
  const [seen, setSeen] = useState<{ step: number; body: string } | null>(null);
  const [changed, setChanged] = useState(false);
  // The draft as the subject now holds it (a conflict refetches it): never the object the dialog opened with.
  const update = opened ? (subject.updates.find((candidate) => candidate.id === opened.id) ?? null) : null;
  const stillDraft = update?.state === StatusUpdateState.DRAFT;

  useEffect(() => {
    if (!opened) return;
    setBody(opened.body);
    setSeen({ step: updateStep(opened), body: opened.body });
    setChanged(false);
    write.clearError();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [opened]);

  // Someone else edited the draft since the person saw it: show the current one and ask again. A
  // local edit of the text is kept; an untouched text follows the draft.
  useEffect(() => {
    if (!update || !seen || (updateStep(update) === seen.step && update.body === seen.body)) return;
    setBody((current) => (current.trim() === seen.body.trim() ? update.body : current));
    setSeen({ step: updateStep(update), body: update.body });
    setChanged(true);
  }, [update, seen]);

  const preview = useMemo(() => (update ? publicPreview(subject, update, body, components) : null), [subject, update, body, components]);
  if (!opened) return null;
  const maintenance = isMaintenance(subject) ? subject : null;
  const canSubmit = !!update && stillDraft && body.trim() !== "" && !write.pending;
  const submit = async () => {
    if (!update) return;
    setChanged(false);
    const res = await write.run((calls) =>
      calls.publishStatusUpdate({
        // The revision the preview was drawn from: if the draft moves again, the server refuses and the dialog shows it.
        ...subjectRef(subject),
        updateId: update.id,
        // Always the text in the preview, never "the draft as written": that may have changed since.
        body: body.trim(),
      })
    );
    const next = answerFor(subject, res);
    if (next) onPublished(next);
  };
  const title = maintenance
    ? maintenance.publishedAt
      ? "Publish update"
      : "Publish the maintenance window"
    : update?.status === StatusIncidentStatus.RESOLVED
      ? "Publish the resolution"
      : "Publish update";

  return (
    <Modal
      open
      onClose={onClose}
      title={title}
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
        {!update || !stillDraft ? (
          <p role="alert" className="text-ui text-ink" data-testid="status-publish-gone">
            This draft is no longer waiting to be published: someone published or discarded it. Close this and check the {maintenance ? "maintenance window" : "incident"}.
          </p>
        ) : (
          <>
            {changed && (
              <p role="status" className="text-meta text-warning-ink" data-testid="status-publish-changed">
                Someone changed this draft while you had it open. Below is what it says now: check the preview, then publish again.
              </p>
            )}
            <FieldRow id={`${id}-body`} label={`${updateStepLabel(update)}: the text`} hint="Edit it before it goes out if you need to; the draft keeps what was written.">
              <textarea id={`${id}-body`} value={body} onChange={(event) => setBody(event.target.value)} rows={5} maxLength={BODY_MAX} className={TEXTAREA} data-testid="status-publish-body" />
            </FieldRow>
            {preview && <PublicPreviewBox preview={preview} />}
            {maintenance && !maintenance.publishedAt && maintenance.silenceAlerts && (
              <p className="text-meta text-ink-muted" data-testid="status-publish-silence">
                Publishing also silences the uptime alerts of {preview?.components.join(", ")} for the window ({formatWindow(tsMs(maintenance.startsAt), tsMs(maintenance.endsAt))}). Not public.
              </p>
            )}
          </>
        )}
        <FormError message={write.error} />
      </div>
    </Modal>
  );
}

// ── Hide ────────────────────────────────────────────────────────────────────

export interface HideDialogProps<T extends StatusSubject> {
  update: StatusUpdate | null;
  onClose: () => void;
  /** The incident or the maintenance window the update is of. */
  subject: T;
  onHidden: (subject: T) => void;
}

export function HideDialog<T extends StatusSubject>({ update, onClose, subject, onHidden }: HideDialogProps<T>) {
  const outside = usePageSeenOutside();
  const id = useId();
  const write = useStatusWrite(writeSubject(subject));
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
    const res = await write.run((calls) => calls.hideStatusUpdate({ ...subjectRef(subject), updateId: update.id, reason: reason.trim() }));
    const next = answerFor(subject, res);
    if (next) onHidden(next);
  };

  return (
    <Modal
      open={!!update}
      onClose={onClose}
      title="Hide update from the status page"
      description={audienceWords(outside).hideDescription}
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
