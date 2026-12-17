// Copyright (c) 2025 Reliant Labs

/**
 * WHEN, the dialog's first and defining choice (report 03 §6.1): a schedule
 * sentence, an app event (GitHub, Slack, Gmail, Twilio — any catalog trigger
 * type), a webhook, or another workflow's run ending.
 *
 * The app events come from the builder palette's Triggers list, so there is
 * one catalog of trigger kinds, not a second one for this dialog. An app
 * event's account (and who it writes as) sits right here beside it, because
 * that is the connection the event arrives through.
 */

import { useEffect, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";

import {
  fetchCatalogEntry,
  useCatalogEntry,
  useDeclaredTriggerRef,
  useEventsPayloadSchema,
  type CatalogEntry,
  type CatalogEntrySummary,
} from "@/hooks/catalog-queries";
import type { ActingIdentityKey } from "@/hooks/trigger-model";
import { useTriggerMatches, type TriggerMatchQuery } from "@/hooks/trigger-queries";
import { integrationOf, triggerFromCatalog } from "@/lib/declaredTriggers";
import { PLATFORM_EVENTS_INTEGRATION } from "@/lib/platformEvents";
import { CELInput } from "../../workflow/CELInput";
import { TriggerPayloadCompletion } from "../../workflow/CELCompletionContext";
import { TriggerSourceFields } from "../../workflow/config/DeclaredTriggerPanel";
import { OnlyFromControl } from "../../workflow/config/OnlyFromControl";
import { ConnectionPicker } from "../../workflow/connections/ConnectionPicker";
import { ConnectIntegrationDialog } from "../../workflow/connections/ConnectIntegrationDialog";
import { StepPalette } from "../../workflow/palette/StepPalette";
import { errorTextClass, fieldClass, hintClass, labelClass } from "../../workflow/run/runFormStyles";
import { ActingIdentityField } from "../ActingIdentityField";
import { TriggerMatchPreview } from "../TriggerMatchPreview";
import { Disclosure } from "./Disclosure";
import { ScheduleSentence } from "./ScheduleSentence";
import { withKind, type WhenKind, type WhenState } from "./whenModel";

const KIND_OPTIONS: Array<{ value: WhenKind; label: string }> = [
  { value: "schedule", label: "On a schedule" },
  { value: "integration", label: "When something happens in an app" },
  { value: "webhook", label: "When a webhook is called" },
  { value: "workflowEvent", label: "When a workflow run ends" },
];

export interface WhenFieldProps {
  idPrefix: string;
  when: WhenState;
  onChange: (when: WhenState) => void;
  /** Shown under the schedule or event once the person tried to save. */
  error?: string;
  /** App events: the connection the events arrive through. */
  connectionId: string;
  onConnectionChange: (connectionId: string) => void;
  actingIdentity: ActingIdentityKey;
  onActingIdentityChange: (value: ActingIdentityKey) => void;
  /** The stored trigger, for "Only from" lookups and its match preview. */
  triggerId?: string;
  /** The project it runs in, for the match preview. */
  projectId?: string;
  /** Rendered under the WHEN: e.g. "Workflows that already handle this". */
  children?: ReactNode;
}

export function WhenField({
  idPrefix,
  when,
  onChange,
  error,
  connectionId,
  onConnectionChange,
  actingIdentity,
  onActingIdentityChange,
  triggerId,
  projectId,
  children,
}: WhenFieldProps) {
  const queryClient = useQueryClient();
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [connectEntry, setConnectEntry] = useState<CatalogEntrySummary | null>(null);
  const [connectOpen, setConnectOpen] = useState(false);
  const id = (name: string) => `${idPrefix}-${name}`;

  const integration = when.event ? integrationOf(when.event) : undefined;
  const resolvedRef = useDeclaredTriggerRef(integration?.integration, integration?.events ?? [], when.catalogRef);
  // Several of an integration's trigger types (Reliant Cloud's platform
  // events) are no one catalog entry: their payloads' union types the
  // filter, and any one of them names the integration's connections.
  const events = useEventsPayloadSchema(when.kind === "integration" ? integration?.integration : undefined, integration?.events ?? []);
  const entry = useCatalogEntry(when.kind === "integration" ? (resolvedRef ?? events.ref) : undefined).data;
  const payloadSchema = events.schema ?? entry?.payloadSchema;
  const filter = when.event?.filter ?? "";
  const platform = integration?.integration === PLATFORM_EVENTS_INTEGRATION;
  const [filterOpen, setFilterOpen] = useState(filter.trim() !== "");
  // One answer for both the filter's type-check and the preview: a source
  // with no readable history (GitHub, Slack) is still type-checked.
  const matchQuery = useDebounced<TriggerMatchQuery | undefined>(
    when.kind === "integration" && integration?.integration && (platform || filter.trim() !== "")
      ? {
          triggerId,
          source: { integration: integration.integration, events: integration.events, match: integration.match },
          filter,
          connectionId: connectionId || undefined,
          projectId,
        }
      : undefined,
    600,
  );
  const matches = useTriggerMatches(matchQuery);
  const filterProblems = matchQuery?.filter === filter ? (matches.data?.filterProblems ?? []) : [];

  const chooseCatalog = async (summary: CatalogEntrySummary) => {
    setPaletteOpen(false);
    let full: CatalogEntry | undefined;
    try {
      full = await fetchCatalogEntry(queryClient, summary.ref);
    } catch {
      full = undefined;
    }
    const events = ((full?.payloadSchema?.properties?.event?.enum ?? []) as unknown[]).map(String);
    onChange(withKind(when, "integration", triggerFromCatalog(summary, events, []), summary.ref));
    // Each app has its own accounts; the last app's does not carry over.
    onConnectionChange("");
  };

  const chooseKind = (kind: WhenKind) => {
    if (kind === "integration") {
      setPaletteOpen(true);
      return;
    }
    onChange(withKind(when, kind));
  };

  return (
    <div className="space-y-3" role="group" aria-label="When it runs" aria-invalid={!!error} aria-describedby={error ? id("error") : undefined}>
      <div className="flex flex-wrap items-center gap-2">
        <label htmlFor={id("kind")} className="sr-only">
          What starts it
        </label>
        <select
          id={id("kind")}
          className={`${fieldClass} w-auto`}
          value={when.kind}
          onChange={(e) => chooseKind(e.target.value as WhenKind)}
        >
          {KIND_OPTIONS.map((option) => (
            <option key={option.value} value={option.value}>
              {option.label}
            </option>
          ))}
        </select>
        {when.kind === "integration" && (
          <button
            type="button"
            onClick={() => setPaletteOpen(true)}
            className="rounded-sm text-xs font-medium text-primary-ink hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {integration?.integration ? "Choose another event" : "Choose the event"}
          </button>
        )}
      </div>

      {when.kind === "schedule" && (
        <ScheduleSentence
          idPrefix={id("when")}
          value={when.schedule}
          timezone={when.timezone}
          onChange={(patch) => onChange({ ...when, schedule: { ...when.schedule, ...patch } })}
          onTimezoneChange={(timezone) => onChange({ ...when, timezone })}
          error={undefined}
        />
      )}

      {when.kind === "webhook" && (
        <p className={hintClass}>
          It runs when something POSTs to its own URL. You get the URL and its token right after you create it.
        </p>
      )}

      {(when.kind === "integration" || when.kind === "workflowEvent") && when.event && (
        <div id={id("event")} tabIndex={-1} className="focus:outline-none">
          <TriggerSourceFields trigger={when.event} catalogRef={resolvedRef} onChange={(event) => onChange({ ...when, event })} />
        </div>
      )}

      {when.kind === "integration" && !integration?.integration && (
        <p className={hintClass}>Pick the app and the event that starts it: a pull request opened, a Slack message, an email.</p>
      )}

      {when.kind === "integration" && integration?.integration && (
        <div className="space-y-4">
          {entry ? (
            <div>
              <ConnectionPicker entry={entry} value={connectionId} onChange={onConnectionChange} onConnect={() => setConnectOpen(true)} />
              <p className={hintClass}>Events reach this automation through this account.</p>
            </div>
          ) : (
            <p className={hintClass}>Your default {integration.integration} account is used.</p>
          )}
          <ActingIdentityField value={actingIdentity} onChange={onActingIdentityChange} />
          <OnlyFromControl
            integration={integration.integration}
            filter={when.event?.filter ?? ""}
            onChange={(filter) => onChange({ ...when, event: { ...when.event!, filter } })}
            connectionId={connectionId || undefined}
            triggerId={triggerId}
            classes={{ label: labelClass, input: fieldClass, hint: hintClass }}
          />
          <Disclosure
            open={filterOpen}
            onToggle={() => setFilterOpen((open) => !open)}
            title="Filter"
            summary={filter.trim() ? "set" : "every event"}
            testId="when-filter"
          >
            <div>
              <label htmlFor={id("filter")} className={labelClass}>
                Only events where
              </label>
              <TriggerPayloadCompletion schema={payloadSchema}>
                <CELInput
                  id={id("filter")}
                  value={filter}
                  onChange={(next) => onChange({ ...when, event: { ...when.event!, filter: next } })}
                  pureExpression
                  hideCELHint
                  placeholder={platform ? 'trigger.payload.data.verdict == "fail"' : "trigger.payload.data.action == 'opened'"}
                />
              </TriggerPayloadCompletion>
              <p className={hintClass}>
                A CEL expression over <code className="font-mono">trigger</code>; type <code className="font-mono">trigger.payload.</code> for the
                event's fields. Events where it is false are recorded as skipped. Empty runs on every event.
              </p>
              {filterProblems.length > 0 && (
                <ul role="alert" className="mt-1 space-y-0.5" data-testid="when-filter-problems">
                  {filterProblems.map((problem) => (
                    <li key={problem} className="text-xs text-warning-ink">
                      {problem}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </Disclosure>
          {platform && (
            <TriggerMatchPreview integration={integration.integration} preview={matches} idle={integration.events.length === 0} />
          )}
        </div>
      )}

      {error && (
        <p id={id("error")} className={errorTextClass} role="alert">
          {error}
        </p>
      )}

      {children}

      <StepPalette
        open={paletteOpen}
        initialKind="trigger"
        onClose={() => setPaletteOpen(false)}
        onChooseBuiltin={() => setPaletteOpen(false)}
        onChooseAction={() => setPaletteOpen(false)}
        onChooseTrigger={(summary) => void chooseCatalog(summary)}
        onChooseBuiltinTrigger={(source) => {
          setPaletteOpen(false);
          onChange(withKind(when, source === "workflow_event" ? "workflowEvent" : source));
        }}
        onConnect={(summary) => setConnectEntry(summary)}
      />
      <ConnectIntegrationDialog
        target={
          connectOpen && integration?.integration && (resolvedRef ?? events.ref)
            ? {
                ref: (resolvedRef ?? events.ref)!,
                integrationId: integration.integration,
                displayName: entry?.summary.integration.displayName ?? integration.integration,
                icon: entry?.summary.integration.icon,
              }
            : connectEntry
              ? {
                  ref: connectEntry.ref,
                  integrationId: connectEntry.integration.id,
                  displayName: connectEntry.integration.displayName,
                  icon: connectEntry.integration.icon,
                }
              : null
        }
        onClose={() => {
          setConnectOpen(false);
          setConnectEntry(null);
        }}
        onConnected={(connection) => onConnectionChange(connection.id)}
      />
    </div>
  );
}

/** value, once it has stopped changing for delayMs: a preview per pause in typing, not per keystroke. */
function useDebounced<T>(value: T, delayMs: number): T {
  const key = JSON.stringify(value ?? null);
  const [settled, setSettled] = useState<{ key: string; value: T }>({ key, value });
  useEffect(() => {
    if (key === settled.key) return;
    const timer = window.setTimeout(() => setSettled({ key, value }), delayMs);
    return () => window.clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- keyed by value's content
  }, [key, delayMs]);
  return settled.value;
}
