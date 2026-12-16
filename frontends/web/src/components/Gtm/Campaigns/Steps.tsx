// Copyright (c) 2026 Reliant Labs

/**
 * A campaign's steps: its checklist (ListCampaignSteps), each with its
 * derived progress ("12/40 researched", read, never stored) and who finished
 * it when. A person checks a step done or back to do, skips it, moves it,
 * notes it and adds one (UpdateCampaignStep, ReorderCampaignSteps,
 * AddCampaignStep, each on the revision on screen). A campaign with no steps
 * yet can start from a template (ListCampaignTemplates,
 * ApplyCampaignTemplate); one with steps cannot, so a template never lands
 * on top of a person's list. Agents move steps forward through their tool.
 */

import { ArrowDown, ArrowUp, Plus, StickyNote } from "lucide-react";
import { useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Textarea from "@/components/forge-ui/textarea";
import { GtmCampaignStepStatus, type GtmCampaignStep } from "@/gen/reliant/v1/gtm_steps_pb";
import { useAddCampaignStep, useApplyCampaignTemplate, useListCampaignSteps, useListCampaignTemplates, useReorderCampaignSteps, useUpdateCampaignStep } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { formatDay, STEP_KIND, StepStatusBadge } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";

/** The longest note a step takes (UpdateCampaignStepRequest.note). */
export const STEP_NOTE_MAX = 2000;

/** A step action's tap target on a phone: at least 32px each way (an xs button is 24px). */
const TAP = "max-sm:h-8 max-sm:min-w-8";

/**
 * A step's derived counter: "12/40 researched", or "12 drafted" for a running
 * count (total 0: no denominator, as the server sends for a DRAFT step);
 * empty when the step has none.
 */
export function progressLabel(step: Pick<GtmCampaignStep, "progress">): string {
  const p = step.progress;
  if (!p) return "";
  const unit = p.unit ? ` ${p.unit}` : "";
  return p.total === 0 ? `${p.done}${unit}` : `${p.done}/${p.total}${unit}`;
}

/** The order after moving the step at `index` by `delta`; the same order when it cannot move. */
export function moveStep<T>(steps: readonly T[], index: number, delta: -1 | 1): T[] {
  const to = index + delta;
  if (to < 0 || to >= steps.length) return [...steps];
  const next = [...steps];
  [next[index], next[to]] = [next[to]!, next[index]!];
  return next;
}

export function StepsPanel({ campaignId }: { campaignId: string }) {
  const orgId = useGtmOrgId();
  const q = useListCampaignSteps({ orgId, campaignId }, { enabled: !!orgId && !!campaignId });
  const steps = q.data?.steps ?? [];
  const onError = useGtmWriteError();
  const update = useUpdateCampaignStep({ onError });
  const reorder = useReorderCampaignSteps({ onError });
  const busy = update.isPending || reorder.isPending;
  const done = steps.filter((s) => s.status === GtmCampaignStepStatus.DONE || s.status === GtmCampaignStepStatus.SKIPPED).length;

  const setStatus = (s: GtmCampaignStep, status: GtmCampaignStepStatus) => update.mutate({ orgId, id: s.id, expectedRevision: s.revision, status });
  const move = (index: number, delta: -1 | 1) =>
    reorder.mutate({ orgId, campaignId, steps: moveStep(steps, index, delta).map((s) => ({ id: s.id, expectedRevision: s.revision })) });

  return (
    <section aria-labelledby="gtm-steps" className="rounded-lg border border-border bg-surface" data-testid="gtm-campaign-steps">
      <div className="flex flex-wrap items-baseline justify-between gap-2 border-b border-border px-4 py-3">
        <h2 id="gtm-steps" className="text-sm font-semibold text-ink">
          Steps
        </h2>
        {steps.length > 0 && (
          <span className="text-xs tabular-nums text-ink-muted" data-testid="gtm-steps-count">
            {done} of {steps.length} done
          </span>
        )}
      </div>
      {q.isPending ? (
        <div className="p-4">
          <SkeletonLoader variant="text" count={4} />
        </div>
      ) : q.isError ? (
        <div className="flex flex-wrap items-center gap-2 px-4 py-4 text-sm text-ink-muted" role="alert">
          The steps could not be read.
          <Button variant="ghost" size="xs" onClick={() => void q.refetch()}>
            Try again
          </Button>
        </div>
      ) : steps.length === 0 ? (
        <TemplatePicker campaignId={campaignId} />
      ) : (
        <ol className="divide-y divide-border">
          {steps.map((s, i) => (
            <StepRow
              key={s.id}
              step={s}
              first={i === 0}
              last={i === steps.length - 1}
              busy={busy}
              onToggle={() => setStatus(s, s.status === GtmCampaignStepStatus.DONE ? GtmCampaignStepStatus.TODO : GtmCampaignStepStatus.DONE)}
              onSkip={() => setStatus(s, s.status === GtmCampaignStepStatus.SKIPPED ? GtmCampaignStepStatus.TODO : GtmCampaignStepStatus.SKIPPED)}
              onMove={(delta) => move(i, delta)}
            />
          ))}
        </ol>
      )}
      {q.isSuccess && <AddStep campaignId={campaignId} />}
    </section>
  );
}

function StepRow({
  step,
  first,
  last,
  busy,
  onToggle,
  onSkip,
  onMove,
}: {
  step: GtmCampaignStep;
  first: boolean;
  last: boolean;
  busy: boolean;
  onToggle: () => void;
  onSkip: () => void;
  onMove: (delta: -1 | 1) => void;
}) {
  const [noting, setNoting] = useState(false);
  const checked = step.status === GtmCampaignStepStatus.DONE;
  const skipped = step.status === GtmCampaignStepStatus.SKIPPED;
  const progress = progressLabel(step);
  const id = `gtm-step-${step.id}`;
  return (
    <li className="px-4 py-3" data-testid="gtm-step" aria-label={step.title}>
      {/* On a phone the actions drop under the text, so the text keeps the row's width. */}
      <div className="flex flex-wrap items-start gap-x-3 sm:flex-nowrap">
        {/* The padding is the checkbox's tap target on a phone (at least 32px); the negative margin keeps the layout. */}
        <label className="-m-2 shrink-0 p-2">
          <input
            id={id}
            type="checkbox"
            className="mt-1 block size-4 accent-ink"
            checked={checked}
            disabled={busy || skipped}
            onChange={onToggle}
            aria-label={`Done: ${step.title}`}
          />
        </label>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <label htmlFor={id} className={`text-sm font-medium ${skipped ? "text-ink-muted line-through" : "text-ink"}`}>
              {step.title}
            </label>
            {STEP_KIND[step.kind] && <span className="text-xs text-ink-muted">{STEP_KIND[step.kind]}</span>}
            {(step.status === GtmCampaignStepStatus.DOING || skipped) && <StepStatusBadge status={step.status} />}
            {progress && (
              <span className="rounded-md bg-surface-sunken px-1.5 py-0.5 text-xs tabular-nums text-ink" data-testid="gtm-step-progress">
                {progress}
              </span>
            )}
          </div>
          {step.descriptionMd && <p className="mt-0.5 whitespace-pre-wrap text-xs text-ink-muted">{step.descriptionMd}</p>}
          {checked && step.doneBy && (
            <p className="mt-1 text-xs text-ink-muted" data-testid="gtm-step-done-by">
              Done by {step.doneBy}
              {step.doneAt ? ` · ${formatDay(step.doneAt)}` : ""}
            </p>
          )}
          {noting ? <NoteEditor step={step} onClose={() => setNoting(false)} /> : step.note && <p className="mt-1 whitespace-pre-wrap rounded-md bg-surface-sunken px-2 py-1 text-xs text-ink">{step.note}</p>}
        </div>
        <div className="flex shrink-0 items-center gap-0.5 max-sm:mt-1 max-sm:basis-full max-sm:pl-5">
          <Button variant="ghost" size="xs" className={TAP} onClick={() => setNoting((v) => !v)} aria-label={`Note: ${step.title}`} aria-expanded={noting} disabled={busy}>
            <StickyNote className="size-3.5" aria-hidden="true" />
          </Button>
          <Button variant="ghost" size="xs" className={TAP} onClick={() => onMove(-1)} disabled={busy || first} aria-label={`Move up: ${step.title}`}>
            <ArrowUp className="size-3.5" aria-hidden="true" />
          </Button>
          <Button variant="ghost" size="xs" className={TAP} onClick={() => onMove(1)} disabled={busy || last} aria-label={`Move down: ${step.title}`}>
            <ArrowDown className="size-3.5" aria-hidden="true" />
          </Button>
          <Button variant="ghost" size="xs" className={TAP} onClick={onSkip} disabled={busy || checked} aria-label={`${skipped ? "Unskip" : "Skip"}: ${step.title}`}>
            {skipped ? "Unskip" : "Skip"}
          </Button>
        </div>
      </div>
    </li>
  );
}

function NoteEditor({ step, onClose }: { step: GtmCampaignStep; onClose: () => void }) {
  const orgId = useGtmOrgId();
  const [note, setNote] = useState(step.note);
  const onError = useGtmWriteError();
  const update = useUpdateCampaignStep({ onSuccess: onClose, onError });
  return (
    <div className="mt-2 space-y-2">
      <Textarea value={note} onChange={(e) => setNote(e.target.value)} rows={2} maxLength={STEP_NOTE_MAX} aria-label={`Note for ${step.title}`} resize="vertical" />
      <div className="flex justify-end gap-2">
        <Button variant="ghost" size="xs" onClick={onClose}>
          Cancel
        </Button>
        <Button
          variant="primary"
          size="xs"
          loading={update.isPending}
          disabled={note.trim() === step.note.trim()}
          onClick={() => update.mutate({ orgId, id: step.id, expectedRevision: step.revision, note: note.trim() })}
        >
          Save note
        </Button>
      </div>
    </div>
  );
}

function AddStep({ campaignId }: { campaignId: string }) {
  const orgId = useGtmOrgId();
  const [title, setTitle] = useState("");
  const onError = useGtmWriteError();
  const add = useAddCampaignStep({ onSuccess: () => setTitle(""), onError });
  const submit = () => title.trim() && add.mutate({ orgId, campaignId, title: title.trim() });
  return (
    <form
      className="flex gap-2 border-t border-border px-4 py-3"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      <Input value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Add a step" aria-label="New step" maxLength={300} />
      <Button type="submit" variant="secondary" size="sm" leftIcon={<Plus />} loading={add.isPending} disabled={!title.trim()}>
        Add step
      </Button>
    </form>
  );
}

const SELECT =
  "h-9 min-w-0 flex-1 rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** No steps yet: start from a template (outreach, blog post, the org's own). */
function TemplatePicker({ campaignId }: { campaignId: string }) {
  const orgId = useGtmOrgId();
  const q = useListCampaignTemplates({ orgId }, { enabled: !!orgId });
  const templates = q.data?.templates ?? [];
  const [key, setKey] = useState("");
  const onError = useGtmWriteError();
  const apply = useApplyCampaignTemplate({ onError });
  const picked = templates.find((t) => t.key === (key || templates[0]?.key));
  return (
    <div className="space-y-3 px-4 py-4" data-testid="gtm-steps-template">
      <p className="text-sm text-ink-muted">No steps yet. Start from a template, or add your own below.</p>
      {q.isError ? (
        <p className="text-sm text-ink-muted">The templates could not be read.</p>
      ) : (
        <div className="flex flex-wrap gap-2">
          <select className={SELECT} value={picked?.key ?? ""} onChange={(e) => setKey(e.target.value)} aria-label="Template" disabled={q.isPending || templates.length === 0}>
            {templates.map((t) => (
              <option key={t.key} value={t.key}>
                {t.name} ({t.steps.length} steps)
              </option>
            ))}
          </select>
          <Button variant="primary" size="sm" disabled={!picked} loading={apply.isPending} onClick={() => picked && apply.mutate({ orgId, campaignId, templateKey: picked.key })}>
            Apply template
          </Button>
        </div>
      )}
      {picked?.descriptionMd && <p className="text-xs text-ink-muted">{picked.descriptionMd}</p>}
    </div>
  );
}
