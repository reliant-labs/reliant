// Copyright (c) 2025 Reliant Labs

/**
 * The events of a Reliant Cloud trigger, picked from every platform event
 * type the catalog has (one generated trigger type each), grouped by family:
 * Releases, Health, Issues & alerts, Security, Tests… A trigger may listen to
 * several, across families; its filter then reads the union of their
 * payloads.
 *
 * Each type is a toggle (aria-pressed), so the picker is a set of buttons a
 * keyboard reaches in order; a group's "All" turns its types on together.
 */

import { useId, useMemo, useState } from "react";

import { useIntegrationTriggerTypes, type CatalogEntrySummary } from "@/hooks/catalog-queries";
import { groupByEventFamily, isEventSelected, setEventsSelected } from "@/lib/platformEvents";
import { cn } from "@/lib/utils";

export interface PlatformEventPickerProps {
  integration: string;
  /** The trigger's events, as IntegrationSource.events (exact or "family.*"). */
  selected: readonly string[];
  onChange: (events: string[]) => void;
  disabled?: boolean;
}

/** The event type a catalog trigger type fires on: its first (generated types have one). */
function typeOf(entry: CatalogEntrySummary): string {
  return entry.events[0] ?? entry.id;
}

export function PlatformEventPicker({ integration, selected, onChange, disabled }: PlatformEventPickerProps) {
  const ids = useId();
  const { types, loading } = useIntegrationTriggerTypes(integration);
  const [query, setQuery] = useState("");
  const known = useMemo(() => types.map(typeOf), [types]);
  const groups = useMemo(() => {
    const q = query.trim().toLowerCase();
    const shown = q
      ? types.filter((t) => typeOf(t).includes(q) || t.displayName.toLowerCase().includes(q) || t.summary.toLowerCase().includes(q))
      : types;
    return groupByEventFamily(shown, typeOf);
  }, [types, query]);
  const count = known.filter((t) => isEventSelected(selected, t)).length;

  if (loading) {
    return (
      <p className="cpv2-field-hint !mt-0" aria-busy="true">
        Loading Reliant Cloud's events…
      </p>
    );
  }

  return (
    <fieldset disabled={disabled} className="space-y-3" data-testid="platform-event-picker">
      <legend className="cpv2-field-label">
        Events
        <span className="ml-1.5 font-normal text-muted-foreground" aria-live="polite">
          {count === 0 ? "none selected" : `${count} selected`}
        </span>
      </legend>
      {types.length > 8 && (
        <div>
          <label htmlFor={`${ids}-find`} className="sr-only">
            Find an event
          </label>
          <input
            id={`${ids}-find`}
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Find an event: verdict, issue, flake…"
            className="cpv2-field-input w-full"
          />
        </div>
      )}
      {groups.length === 0 && <p className="cpv2-field-hint !mt-0">No event matches “{query}”.</p>}
      {groups.map((group) => {
        const groupTypes = group.items.map(typeOf);
        const allOn = groupTypes.every((t) => isEventSelected(selected, t));
        const headingId = `${ids}-${group.id}`;
        return (
          <div key={group.id} role="group" aria-labelledby={headingId} className="space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <span id={headingId} className="text-xs font-medium text-muted-foreground">
                {group.label}
              </span>
              <button
                type="button"
                onClick={() => onChange(setEventsSelected(selected, groupTypes, !allOn, known))}
                className="rounded-md text-xs font-medium text-primary-ink hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                aria-label={`${allOn ? "Clear" : "Select all"} ${group.label}`}
              >
                {allOn ? "Clear" : "All"}
              </button>
            </div>
            <div className="flex flex-wrap gap-1.5">
              {group.items.map((entry) => {
                const eventType = typeOf(entry);
                const on = isEventSelected(selected, eventType);
                return (
                  <button
                    key={entry.ref}
                    type="button"
                    aria-pressed={on}
                    title={`${eventType}: ${entry.summary}`}
                    data-event-type={eventType}
                    onClick={() => onChange(setEventsSelected(selected, [eventType], !on, known))}
                    className={cn(
                      "rounded-full border px-2.5 py-0.5 text-xs focus:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                      on
                        ? "border-primary bg-primary text-primary-foreground"
                        : "border-border text-muted-foreground hover:bg-foreground/5 hover:text-foreground",
                    )}
                  >
                    {entry.displayName}
                  </button>
                );
              })}
            </div>
          </div>
        );
      })}
    </fieldset>
  );
}
