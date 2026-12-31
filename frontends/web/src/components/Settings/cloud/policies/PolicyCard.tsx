// Copyright (c) 2025 Reliant Labs

/**
 * The shell every policy card shares: its title, its mode badge, the
 * plain-language statement of what it does, where it is applied, and, for an
 * admin, the switch that adds or removes the rule and its mode. A card fills
 * in only its own value.
 *
 * Every rule starts in AUDIT: turning a section on never blocks anything until
 * an admin chooses Enforce. Enforce is offered only where the servers enforce
 * the section (policyEnforcement.ts). A rule already saved as Enforce keeps
 * that mode, and the card says it only counts for now.
 */

import { Children, useState, type ReactNode } from "react";

import Badge from "@/components/forge-ui/badge";
import Tag from "@/components/forge-ui/tag";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { OrgPolicyMode } from "@/gen/controlplane/controlplane/v1/org_policy_pb";
import type { PolicyViolation } from "@/services/controlPlane/orgPolicy";
import type { MyOrg } from "@/services/controlPlane/orgs";

import { isEnforceMode, SECTION_CHECKED_BY, SECTION_TITLES, type SectionKey } from "./policyDocument";
import { canEnforce, enforcementNote, modeBadge, type SectionEnforcement } from "./policyEnforcement";

/** What every card receives: its section of the draft, and how to change it. */
export interface PolicyCardProps<T> {
  value: T | undefined;
  onChange: (next: T | undefined) => void;
  editable: boolean;
  org: MyOrg;
  /** What the servers do with this section today. */
  enforcement: SectionEnforcement;
  /** The draft's section differs from the saved one. */
  changed: boolean;
  /** The last preview's refusals for this section. */
  violations: PolicyViolation[];
}

export const selectClass =
  "rounded-md border border-border bg-background px-2 py-1 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-ring disabled:opacity-60";

interface ShellProps {
  section: SectionKey;
  /** The section is set in the draft. */
  enabled: boolean;
  mode: OrgPolicyMode | undefined;
  enforcement: SectionEnforcement;
  editable: boolean;
  changed: boolean;
  violations: PolicyViolation[];
  /** Adds the section (with its defaults, in audit) or removes it. */
  onEnable: (on: boolean) => void;
  onModeChange: (mode: OrgPolicyMode) => void;
  /** What the rule does, in a sentence or two. */
  summary: ReactNode;
  /** The editor or the read-only value. Shown only while the section is on. */
  children?: ReactNode;
  /** What the card says while the section is off. */
  offSummary: string;
}

export function PolicyCardShell({ section, enabled, mode, enforcement, editable, changed, violations, onEnable, onModeChange, summary, children, offSummary }: ShellProps) {
  const title = SECTION_TITLES[section];
  const headingId = `policy-${section}-heading`;
  const enforceMode = isEnforceMode(mode);
  // The page remounts its cards whenever it loads a version, so this is the
  // loaded mode: one saved as Enforce can be chosen again after a change of mind.
  const [loadedAsEnforce] = useState(enforceMode);
  const active = canEnforce(enforcement);
  const offerEnforce = active || enforceMode || loadedAsEnforce;
  const note = enabled ? enforcementNote(enforceMode, enforcement, editable) : null;
  return (
    <section className="rounded-lg border border-border bg-card" aria-labelledby={headingId} data-testid={`policy-card-${section}`}>
      <header className="flex flex-wrap items-start gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0 flex-1">
          <h3 id={headingId} className="flex flex-wrap items-center gap-2 text-sm font-semibold text-foreground">
            {title}
            {enabled ? <Badge {...modeBadge(enforceMode, enforcement)} size="sm" /> : <span className="text-xs font-normal text-muted-foreground">Off</span>}
            {changed && <Tag tone="warning">Unsaved</Tag>}
          </h3>
          <p className="mt-1 text-sm text-muted-foreground" data-testid={`policy-summary-${section}`}>
            {enabled ? summary : offSummary}
          </p>
          {note && (
            <p className="mt-1 text-xs text-muted-foreground" data-testid={`policy-enforcement-${section}`}>
              {note}
            </p>
          )}
        </div>
        {editable && (
          <div className="flex items-center gap-3">
            {enabled && offerEnforce && (
              <label className="flex items-center gap-2 text-xs text-muted-foreground">
                Mode
                <select
                  aria-label={`${title} mode`}
                  className={selectClass}
                  value={enforceMode ? "enforce" : "audit"}
                  onChange={(e) => onModeChange(e.target.value === "enforce" ? OrgPolicyMode.ENFORCE : OrgPolicyMode.AUDIT)}
                >
                  <option value="audit">Audit only</option>
                  <option value="enforce">{active ? "Enforce" : "Enforce (not active yet)"}</option>
                </select>
              </label>
            )}
            <ToggleSwitch checked={enabled} onChange={onEnable} ariaLabel={`${title} policy`} size="sm" />
          </div>
        )}
      </header>

      {violations.length > 0 && (
        <ul role="alert" className="space-y-1 border-b border-border px-4 py-3 text-sm text-destructive-ink" data-testid={`policy-violations-${section}`}>
          {violations.map((v, i) => (
            <li key={`${v.field}-${i}`}>{v.message}</li>
          ))}
        </ul>
      )}

      {enabled && Children.toArray(children).length > 0 && <div className="space-y-4 px-4 py-3">{children}</div>}

      <p className="border-t border-border px-4 py-2 text-xs text-muted-foreground">{SECTION_CHECKED_BY[section]}</p>
    </section>
  );
}

/** A labelled group of checkboxes, one per option. `locked` options cannot be unticked (the last one of a list that may not be empty). */
export function CheckList({
  legend,
  options,
  checked,
  onToggle,
  locked,
}: {
  legend: string;
  options: ReadonlyArray<{ id: string; label: string; hint?: string }>;
  checked: ReadonlySet<string>;
  onToggle: (id: string, on: boolean) => void;
  locked?: ReadonlySet<string>;
}) {
  return (
    <fieldset className="space-y-1.5">
      <legend className="mb-1 text-xs font-medium text-muted-foreground">{legend}</legend>
      <div className="grid gap-1.5 sm:grid-cols-2">
        {options.map((o) => (
          <label key={o.id} className="flex items-start gap-2 text-sm text-foreground">
            <input
              type="checkbox"
              className="mt-0.5 h-4 w-4 accent-primary"
              checked={checked.has(o.id)}
              disabled={locked?.has(o.id)}
              onChange={(e) => onToggle(o.id, e.target.checked)}
            />
            <span className="min-w-0">
              {o.label}
              {o.hint && <span className="block text-xs text-muted-foreground">{o.hint}</span>}
            </span>
          </label>
        ))}
      </div>
    </fieldset>
  );
}

/** A read-only list of values as tags; `empty` when there are none. */
export function TagList({ items, empty, testId }: { items: string[]; empty: string; testId?: string }) {
  if (items.length === 0) return <p className="text-sm text-muted-foreground" data-testid={testId}>{empty}</p>;
  return (
    <div className="flex flex-wrap gap-1.5" data-testid={testId}>
      {items.map((i) => (
        <Tag key={i}>{i}</Tag>
      ))}
    </div>
  );
}

/** "a, b and c". */
export function listWords(items: string[]): string {
  if (items.length <= 1) return items.join("");
  return `${items.slice(0, -1).join(", ")} and ${items[items.length - 1]}`;
}
