// Copyright (c) 2025 Reliant Labs

/**
 * "Who gets it?" — the controls that decide who gets a flag, and the actions
 * that apply it: off, on for everyone, on for a percentage (gradual rollout),
 * or compare versions (an experiment with one success metric, asked for only
 * there).
 *
 * Two kinds of state live here, and the copy keeps them apart:
 *   - the DRAFT (users or accounts, who is eligible, the split, the metric)
 *     is what the next launch freezes. "Save draft" writes it, and a launch
 *     or a roll-out that starts a run saves it first when it changed. A new
 *     revision never discards what the reader typed and did not save
 *     (rebaseDraft);
 *   - the LIVE percentage moves within a run (Ramp): raising it only adds
 *     people, lowering it and raising it again returns the same people.
 *
 * A rollout keeps the run it started with, audience included, so while one is
 * running the audience is shown, not offered for editing.
 *
 * Every write goes through `onWrite`, which owns the revision check, the
 * approval flow and the conflict notice (ChangeDetail).
 */

import { useId, useMemo, useState } from "react";
import { AlertTriangle } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import { NO_REFETCH, useChangeWrites, type ChangeReply } from "@/hooks/changes-queries";
import { endChangeRunRequest, launchChangeRequest, rampChangeRequest, rollOutChangeRequest, updateChangeDraftRequest } from "@/services/controlPlane/changes/changesRequests";
import type { Change, ChangeAudience, ChangeDraftEdit, ChangeMetric, ChangeSplitArm, ChangeUnit } from "@/services/controlPlane/changes/changesTypes";

import { FIELD, segmentTone, SEGMENTED } from "../controlStyles";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { boolValueOf, defaultsOn, evenSplit, formatBp, isOff, offLabel, onVariantOf, parsePercent, splitTotal, stopLabel, UNIT_LABELS, WHO_GETS_IT, whoGetsItOf, type WhoGetsIt as Who } from "./changeModel";
import { TurnOnConfirm } from "./TurnOnConfirm";

/** One write: a label for the approval and busy states, and the call (a step-up code when retried after approval). */
export type ChangeWrite = (label: string, write: (stepUpCode?: string) => Promise<ChangeReply>) => Promise<Change | null>;

export interface WhoGetsItProps {
  change: Change;
  /** The release's declarations could not be read, so a missing one says nothing. */
  unreadable?: boolean;
  envName: string;
  initialWho?: Who;
  busy: string | null;
  onWrite: ChangeWrite;
  /** The kill switch, behind the page's own confirmation. */
  onTurnOff: () => void;
}

interface Draft {
  unit: ChangeUnit;
  eligible: "everyone" | "attribute";
  attribute: string;
  values: string;
  split: ChangeSplitArm[];
  metricEvent: string;
  metricProp: string;
  metricPropValue: string;
  metricWindow: string;
  metricMinSample: string;
  metricControl: string;
}

function draftOf(change: Change, variants: string[]): Draft {
  const m = change.metric;
  return {
    unit: change.unit,
    eligible: change.audience ? "attribute" : "everyone",
    attribute: change.audience?.attribute ?? "",
    values: change.audience?.in.join(", ") ?? "",
    split: change.split.length > 0 ? change.split : evenSplit(variants),
    metricEvent: m?.event ?? "",
    metricProp: m?.prop ?? "",
    metricPropValue: m?.propValue ?? "",
    metricWindow: m?.windowHours ? String(m.windowHours) : "",
    metricMinSample: m?.minSamplePerArm ? String(m.minSamplePerArm) : "",
    // "" is the server's default: the declared default version.
    metricControl: m?.controlVariant ?? "",
  };
}

function audienceOf(d: Draft): ChangeAudience | null {
  if (d.eligible === "everyone") return null;
  const values = d.values
    .split(",")
    .map((v) => v.trim())
    .filter(Boolean);
  return { attribute: d.attribute.trim(), in: values };
}

function metricOf(d: Draft): ChangeMetric | null {
  if (!d.metricEvent.trim()) return null;
  return {
    event: d.metricEvent.trim(),
    prop: d.metricProp.trim(),
    propValue: d.metricPropValue.trim(),
    windowHours: Number(d.metricWindow) || 0,
    minSamplePerArm: Number(d.metricMinSample) || 0,
    controlVariant: d.metricControl,
  };
}

const sameAudience = (a: ChangeAudience | null, b: ChangeAudience | null) => JSON.stringify(a) === JSON.stringify(b);

/** A new server draft under the reader's unsaved edits: a field they changed stays as they left it. */
function rebaseDraft(base: Draft, mine: Draft, theirs: Draft): Draft {
  const out = { ...theirs };
  for (const key of Object.keys(mine) as (keyof Draft)[]) {
    if (JSON.stringify(mine[key]) !== JSON.stringify(base[key])) Object.assign(out, { [key]: mine[key] });
  }
  // An edit the server now holds is saved, however it was typed ("a,b" is "a, b"): it must not outlive a later change.
  if (sameAudience(audienceOf(out), audienceOf(theirs))) Object.assign(out, { eligible: theirs.eligible, attribute: theirs.attribute, values: theirs.values });
  return out;
}

const percentOf = (change: Change) => (change.percentBp > 0 ? formatBp(change.percentBp) : "5");

const sameMetric = (a: ChangeMetric | null, b: ChangeMetric | null) =>
  JSON.stringify(a && { ...a, controlVariant: a.controlVariant || "" }) === JSON.stringify(b && { ...b, controlVariant: b.controlVariant || "" });

/** The draft edit `d` makes to `change`, or null when it makes none. */
export function draftEdit(change: Change, d: Draft, who: Who): ChangeDraftEdit | null {
  const edit: ChangeDraftEdit = {};
  if (d.unit !== change.unit) edit.unit = d.unit;
  const audience = audienceOf(d);
  if (!sameAudience(audience, change.audience)) edit.audience = audience;
  if (who === "compare") {
    if (JSON.stringify(d.split) !== JSON.stringify(change.split)) edit.split = d.split;
    const metric = metricOf(d);
    if (!sameMetric(metric, change.metric)) edit.metric = metric;
  }
  return Object.keys(edit).length > 0 ? edit : null;
}

export function WhoGetsIt({ change, unreadable, envName, initialWho, busy, onWrite, onTurnOff }: WhoGetsItProps) {
  const writes = useChangeWrites();
  const id = useId();
  // The demo console: every write is off, and the action row says why (obsReadOnly.tsx).
  const lock = useObsReadOnly();
  const variants = useMemo(() => change.declaration?.variants.map((v) => v.name) ?? [], [change.declaration]);
  const defaultVariant = change.declaration?.defaultVariant ?? "";
  const newVariant = variants.find((v) => v !== defaultVariant) ?? variants[0] ?? "";
  const [who, setWho] = useState<Who>(initialWho ?? whoGetsItOf(change));
  const [variant, setVariant] = useState(change.everyoneVariant || change.rolloutVariant || newVariant);
  const [percent, setPercent] = useState(() => percentOf(change));
  const [draft, setDraft] = useState<Draft>(() => draftOf(change, variants));
  const [confirming, setConfirming] = useState<"everyone" | "share" | "ramp" | "end" | null>(null);

  // A new revision from the server (a write, a conflict refetch) updates the
  // fields the reader has not edited and keeps the ones they have. Keyed on
  // the revision, not the object: a background refetch of the same revision
  // moves nothing.
  const at = `${change.id}@${change.revision}`;
  const seenNow = () => ({ at, id: change.id, mode: change.mode, run: change.currentRun?.id ?? "", draft: draftOf(change, variants), percent: percentOf(change) });
  const [seen, setSeen] = useState(seenNow);
  if (seen.at !== at) {
    const next = seenNow();
    const same = seen.id === change.id;
    setSeen(next);
    setDraft(same ? rebaseDraft(seen.draft, draft, next.draft) : next.draft);
    if (!same || percent === seen.percent) setPercent(next.percent);
    // What is live moved (turned on or off, a run ended): show that. A preview list being switched on moves nothing here.
    const previewOn = seen.mode === "off" && change.mode === "preview";
    if (!same || (!previewOn && (seen.mode !== next.mode || seen.run !== next.run))) setWho(whoGetsItOf(change));
  }

  const set = (patch: Partial<Draft>) => setDraft((d) => ({ ...d, ...patch }));
  const percentBp = parsePercent(percent);
  const edit = draftEdit(change, draft, who);
  const declared = !!change.declaration;
  const running = !!change.currentRun;
  // A rollout keeps the open run, audience and all, whichever run it is.
  const targetingLocked = who === "some" && running;
  const audience = audienceOf(draft);
  const audienceInvalid = !targetingLocked && !!audience && (!audience.attribute || audience.in.length === 0);
  // A public flag's snapshot carries its audience values exactly as typed.
  const publishesAccountIds = audience?.attribute === "account" && !change.declaration?.isPrivate;
  // A plain on/off flag needs no version picker, unless what is picked is not "on".
  const onVariant = onVariantOf(change.declaration);
  const plainSwitch = onVariant !== "" && variant === onVariant;
  const keepsOn = defaultsOn(change.declaration);
  const everyoneLabel = plainSwitch
    ? "Turn on for everyone"
    : keepsOn && boolValueOf(change.declaration, variant) === "false"
      ? "Turn off for everyone"
      : `Give everyone ${variant || "this version"}`;
  // "On" only where the answer means on: a kill switch or a string flag picks a version for everyone.
  const answerLabel = (value: Who, label: string) => (value === "off" ? offLabel(change.declaration) : value === "everyone" && declared && !onVariant ? "Everyone" : label);
  const splitInvalid = who === "compare" && splitTotal(draft.split) !== 10000;
  const metricMissing = who === "compare" && !draft.metricEvent.trim();
  const isBusy = busy !== null || lock.readOnly;
  // A running rollout's percentage moves by a ramp, which names no version;
  // another version is a new roll-out of it (and is approved as one).
  const rampsRollout = change.mode === "rollout" && running && variant === change.rolloutVariant;

  const share = `${formatBp(percentBp ?? 0)}%`;
  const shareLabel = plainSwitch ? `Turn on for ${share}` : `Give ${share} ${variant}`;
  // A percentage of 100 is the same step as "on for everyone", so it asks the same.
  const asksAtFull = change.approvalRequired && percentBp === 10000;

  /** Save the draft if it changed; the revision the next write must name. Null when the save failed. */
  const saveDraft = async (): Promise<number | null> => {
    if (!edit) return change.revision;
    const saved = await onWrite("Save draft", () => writes.updateChangeDraft(updateChangeDraftRequest(change.id, change.revision, edit), NO_REFETCH));
    return saved ? saved.revision : null;
  };

  const launch = async () => {
    const revision = await saveDraft();
    if (revision === null || percentBp === null) return;
    await onWrite(running ? "Restart comparing" : "Start comparing", (stepUpCode) =>
      writes.launchChange(launchChangeRequest(change.id, percentBp, { expectedRevision: revision, stepUpCode }), NO_REFETCH)
    );
  };
  const ramp = () =>
    percentBp !== null && onWrite(`Change to ${formatBp(percentBp)}%`, (stepUpCode) =>
      writes.rampChange(rampChangeRequest(change.id, percentBp, { expectedRevision: change.revision, stepUpCode }), NO_REFETCH)
    );
  const rollOut = async (everyone: boolean) => {
    const revision = everyone || running ? change.revision : await saveDraft();
    if (revision === null || (!everyone && percentBp === null)) return;
    await onWrite(everyone ? everyoneLabel : shareLabel, (stepUpCode) =>
      writes.rollOutChange(rollOutChangeRequest(change.id, { expectedRevision: revision, stepUpCode, variant, everyone, percentBp: percentBp ?? 0 }), NO_REFETCH)
    );
  };

  const endLabel = change.mode === "experiment" ? "End comparison" : "End rollout";
  const endRun = () => onWrite(endLabel, () => writes.endChangeRun(endChangeRunRequest(change.id, change.revision), NO_REFETCH));

  const variantSelect = !plainSwitch && (
    <label className="flex items-center gap-2 text-ui text-ink">
      Version
      <select value={variant} onChange={(event) => setVariant(event.target.value)} className={FIELD} data-testid="who-variant" disabled={!declared}>
        {variants.map((v) => (
          <option key={v} value={v}>
            {v}
            {v === defaultVariant ? " (default)" : ""}
          </option>
        ))}
      </select>
    </label>
  );
  const percentInput = (
    <label className="flex items-center gap-2 text-ui text-ink">
      {who === "compare" ? "Include" : "Percentage"}
      <span className="relative">
        <input
          inputMode="decimal"
          value={percent}
          onChange={(event) => setPercent(event.target.value)}
          className={`${FIELD} w-20 pr-6 tabular-nums`}
          aria-label="Percentage"
          aria-invalid={percentBp === null}
          data-testid="who-percent"
        />
        <span className="pointer-events-none absolute right-2 top-1/2 -translate-y-1/2 text-ui text-ink-muted">%</span>
      </span>
    </label>
  );

  const actionReason =
    who === "off"
      ? null
      : !declared
        ? unreadable
          ? "Turning this on waits until the release can be read."
          : "Turning this on waits for a release that declares the flag."
        : percentBp === null && who !== "everyone"
          ? "Enter a percentage from 0 to 100."
          : audienceInvalid
            ? "Name the attribute and at least one value."
            : splitInvalid
              ? "The split must add up to 100%."
              : metricMissing
                ? "Pick a success metric to compare against."
                : null;

  return (
    <Card padding="none" aria-labelledby={`${id}-title`}>
      <div className="space-y-4 p-4">
        <div className="space-y-1.5">
          <h2 id={`${id}-title`} className="text-section text-ink">
            Who gets it?
          </h2>
          <div className={SEGMENTED} role="radiogroup" aria-label="Who gets it?">
            {WHO_GETS_IT.map((option) => (
              <button
                key={option.value}
                type="button"
                role="radio"
                aria-checked={who === option.value}
                onClick={() => setWho(option.value)}
                className={`rounded-md px-3 py-1 text-ui ${segmentTone(who === option.value)}`}
              >
                {answerLabel(option.value, option.label)}
              </button>
            ))}
          </div>
          <p className="text-ui text-ink-muted">{WHO_GETS_IT.find((option) => option.value === who)?.hint}</p>
        </div>

        {targetingLocked && change.currentRun && (
          <div className="space-y-1" data-testid="who-targeting-fixed">
            <p className="text-ui text-ink">
              {`Percentage of ${UNIT_LABELS[change.currentRun.unit].label.toLowerCase()}. `}
              {change.currentRun.audience ? `Only where ${change.currentRun.audience.attribute} is one of ${change.currentRun.audience.in.join(", ")}.` : "Anyone can be included."}
            </p>
            <p className="text-ui text-ink-muted">This is fixed while the run is open. To change who is included, end it and start a new one, which picks different people.</p>
          </div>
        )}

        {(who === "compare" || (who === "some" && !targetingLocked)) && (
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="space-y-1.5">
              <label htmlFor={`${id}-unit`} className="block text-ui font-medium text-ink">
                Percentage of
              </label>
              <select id={`${id}-unit`} value={draft.unit} onChange={(event) => set({ unit: event.target.value as ChangeUnit })} className={`${FIELD} w-full`}>
                {(Object.keys(UNIT_LABELS) as ChangeUnit[]).map((u) => (
                  <option key={u} value={u}>
                    {UNIT_LABELS[u].label}
                  </option>
                ))}
              </select>
              <p className="text-ui text-ink-muted">{UNIT_LABELS[draft.unit].hint}</p>
            </div>
            <div className="space-y-1.5">
              <label htmlFor={`${id}-eligible`} className="block text-ui font-medium text-ink">
                Who can be included
              </label>
              <select
                id={`${id}-eligible`}
                value={draft.eligible}
                onChange={(event) => set({ eligible: event.target.value as Draft["eligible"] })}
                className={`${FIELD} w-full`}
              >
                <option value="everyone">Everyone</option>
                <option value="attribute">Only people with a certain value</option>
              </select>
              {draft.eligible === "attribute" && (
                <div className="flex flex-wrap items-center gap-2">
                  <input
                    value={draft.attribute}
                    onChange={(event) => set({ attribute: event.target.value })}
                    placeholder="plan"
                    aria-label="Attribute"
                    className={`${FIELD} w-28 font-mono`}
                  />
                  <span className="text-ui text-ink-muted">is one of</span>
                  <input
                    value={draft.values}
                    onChange={(event) => set({ values: event.target.value })}
                    placeholder="pro, team"
                    aria-label="Values, comma separated"
                    className={`${FIELD} min-w-0 flex-1`}
                  />
                </div>
              )}
              {publishesAccountIds && (
                <p className="flex items-start gap-2 text-ui text-ink" data-testid="who-account-ids-public">
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
                  <span>These organization IDs will be publicly readable: anyone who can open your site can see this list. To target one organization, set “Percentage of” to Accounts, save the draft and add its ID to the preview list below instead, which publishes only a hash.</span>
                </p>
              )}
            </div>
          </div>
        )}

        {who === "compare" && declared && (
          <div className="space-y-4">
            <div className="space-y-1.5">
              <p className="text-ui font-medium text-ink">Split</p>
              <div className="flex flex-wrap gap-3">
                {draft.split.map((arm, i) => (
                  <label key={arm.variant} className="flex items-center gap-2 text-ui text-ink">
                    <span className="font-mono">{arm.variant}</span>
                    <input
                      inputMode="decimal"
                      value={formatBp(arm.weightBp)}
                      onChange={(event) => {
                        const bp = parsePercent(event.target.value) ?? 0;
                        set({ split: draft.split.map((a, j) => (j === i ? { ...a, weightBp: bp } : a)) });
                      }}
                      aria-label={`${arm.variant} share, percent`}
                      className={`${FIELD} w-16 tabular-nums`}
                    />
                    <span className="text-ui text-ink-muted">%</span>
                  </label>
                ))}
              </div>
              {splitInvalid && <p className="text-ui text-danger-ink">The split adds up to {formatBp(splitTotal(draft.split))}%, not 100%.</p>}
            </div>
            <MetricPicker draft={draft} set={set} variants={draft.split.map((a) => a.variant)} defaultVariant={defaultVariant} />
          </div>
        )}

        {edit && (
          <div className="flex items-center gap-3">
            <Button variant="outline" size="sm" onClick={() => void saveDraft()} disabled={isBusy || audienceInvalid || splitInvalid} loading={busy === "Save draft"}>
              Save draft
            </Button>
            <span className="text-ui text-ink-muted">
              {change.mode === "experiment"
                ? "Unsaved, and not part of the running comparison. Restart it to apply them."
                : running
                  ? "Unsaved. What is running now keeps its own settings."
                  : "Unsaved changes. Starting saves them first."}
            </span>
          </div>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-3 border-t border-border px-4 py-3" data-testid="who-actions">
        {who === "off" &&
          (isOff(change) ? (
            <span className="text-ui text-ink">
              {change.declaration ? (
                <>
                  {keepsOn ? "Stopped." : "Off now."} Everyone gets the default, <code className="font-mono">{defaultVariant}</code>.
                </>
              ) : (
                "Off now. Everyone gets the default."
              )}
            </span>
          ) : (
            <Button variant="danger" onClick={onTurnOff} disabled={isBusy} loading={busy === "Turn off"}>
              {stopLabel(change.declaration)}
            </Button>
          ))}
        {who === "everyone" && (
          <>
            {variantSelect}
            <Button
              variant="primary"
              onClick={() => (change.approvalRequired ? setConfirming("everyone") : void rollOut(true))}
              disabled={isBusy || !declared || !variant}
              loading={busy === everyoneLabel}
            >
              {everyoneLabel}
            </Button>
          </>
        )}
        {who === "some" && (
          <>
            {variantSelect}
            {percentInput}
            {rampsRollout ? (
              <Button variant="primary" onClick={() => (asksAtFull ? setConfirming("ramp") : void ramp())} disabled={isBusy || !!actionReason} loading={busy?.startsWith("Change to")}>
                Change to {formatBp(percentBp ?? 0)}%
              </Button>
            ) : (
              <Button variant="primary" onClick={() => (asksAtFull ? setConfirming("share") : void rollOut(false))} disabled={isBusy || !!actionReason || !variant} loading={busy === shareLabel}>
                {shareLabel}
              </Button>
            )}
          </>
        )}
        {who === "compare" && (
          <>
            {percentInput}
            {change.mode === "experiment" && running ? (
              <>
                <Button variant="primary" onClick={() => void ramp()} disabled={isBusy || percentBp === null} loading={busy?.startsWith("Change to")}>
                  Change to {formatBp(percentBp ?? 0)}%
                </Button>
                <Button variant="outline" onClick={() => void launch()} disabled={isBusy || !!actionReason} loading={busy === "Restart comparing"}>
                  Restart with these settings
                </Button>
              </>
            ) : (
              <Button variant="primary" onClick={() => void launch()} disabled={isBusy || !!actionReason} loading={busy === "Start comparing"} data-testid="who-launch">
                Start comparing
              </Button>
            )}
          </>
        )}
        {lock.readOnly ? (
          <span className="text-ui text-ink-muted" data-testid="who-read-only">{lock.reason}</span>
        ) : (
          actionReason && <span className="text-ui text-ink-muted">{actionReason}</span>
        )}
        {change.approvalRequired && who !== "off" && !actionReason && !lock.readOnly && <span className="text-ui text-ink-muted">This environment needs a person's approval to give this to more people.</span>}
        {running && (
          <Button variant="ghost" className="ml-auto" onClick={() => setConfirming("end")} disabled={isBusy} loading={busy === endLabel}>
            {endLabel}
          </Button>
        )}
      </div>

      <TurnOnConfirm
        open={confirming === "everyone" || confirming === "share" || confirming === "ramp"}
        flagKey={change.key}
        envName={envName}
        confirmLabel={confirming === "ramp" ? `Change to ${share}` : confirming === "share" ? shareLabel : everyoneLabel}
        version={plainSwitch ? undefined : variant}
        // An open run keeps its own targeting; a new one freezes the draft's.
        among={confirming === "everyone" ? undefined : targetingLocked && change.currentRun ? change.currentRun : { unit: draft.unit, audience }}
        onCancel={() => setConfirming(null)}
        onPercentage={
          confirming === "everyone"
            ? () => {
                setConfirming(null);
                setWho("some");
              }
            : undefined
        }
        onConfirm={() => {
          const asked = confirming;
          setConfirming(null);
          void (asked === "ramp" ? ramp() : rollOut(asked === "everyone"));
        }}
      />
      <ConfirmationDialog
        open={confirming === "end"}
        title={`${endLabel} of ${change.key} in ${envName}?`}
        description="Everyone gets the default again. Teammates on the preview list keep their version."
        confirmLabel={endLabel}
        variant="warning"
        onCancel={() => setConfirming(null)}
        onConfirm={() => {
          setConfirming(null);
          void endRun();
        }}
      />
    </Card>
  );
}

function MetricPicker({ draft, set, variants, defaultVariant }: { draft: Draft; set: (patch: Partial<Draft>) => void; variants: string[]; defaultVariant: string }) {
  const id = useId();
  return (
    <fieldset className="space-y-2">
      <legend className="text-ui font-medium text-ink">Success metric</legend>
      <p className="text-ui text-ink-muted">The share of people in each version who do this within the window. Use an event your app already tracks.</p>
      <div className="flex flex-wrap items-center gap-2">
        <input
          value={draft.metricEvent}
          onChange={(event) => set({ metricEvent: event.target.value })}
          placeholder="checkout_completed"
          aria-label="Event name"
          className={`${FIELD} w-56 font-mono`}
          data-testid="metric-event"
        />
        <span className="text-ui text-ink-muted">where</span>
        <input value={draft.metricProp} onChange={(event) => set({ metricProp: event.target.value })} placeholder="property" aria-label="Property (optional)" className={`${FIELD} w-28 font-mono`} />
        <span className="text-ui text-ink-muted">=</span>
        <input value={draft.metricPropValue} onChange={(event) => set({ metricPropValue: event.target.value })} placeholder="value" aria-label="Property value (optional)" className={`${FIELD} w-28`} />
      </div>
      <div className="flex flex-wrap items-center gap-4">
        <label htmlFor={`${id}-window`} className="flex items-center gap-2 text-ui text-ink">
          Within
          <input id={`${id}-window`} inputMode="numeric" value={draft.metricWindow} onChange={(event) => set({ metricWindow: event.target.value.replace(/\D/g, "") })} placeholder="168" className={`${FIELD} w-20 tabular-nums`} />
          hours
        </label>
        <label htmlFor={`${id}-min`} className="flex items-center gap-2 text-ui text-ink">
          At least
          <input id={`${id}-min`} inputMode="numeric" value={draft.metricMinSample} onChange={(event) => set({ metricMinSample: event.target.value.replace(/\D/g, "") })} placeholder="default" className={`${FIELD} w-24 tabular-nums`} />
          people per version before deciding
        </label>
        <label htmlFor={`${id}-control`} className="flex items-center gap-2 text-ui text-ink">
          Compared against
          <select id={`${id}-control`} value={draft.metricControl} onChange={(event) => set({ metricControl: event.target.value })} className={FIELD}>
            <option value="">{defaultVariant ? `${defaultVariant} (the default)` : "the default"}</option>
            {variants.map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </select>
        </label>
      </div>
    </fieldset>
  );
}
