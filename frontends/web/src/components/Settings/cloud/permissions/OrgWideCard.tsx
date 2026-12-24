/**
 * "Everywhere in the org": one level, plus the org-wide permissions held
 * beyond it ("Also allowed").
 *
 * A level is a name for a set of org-wide scopes (orgPermissions.ts); the
 * server stores the scopes. Changing level swaps the old level's scopes for
 * the new one's and keeps the extras, and a change that takes anything away
 * says what before it is saved. A level holding a scope the caller cannot
 * grant is not offered: the server would refuse the whole edit.
 */

import { useId, useState } from "react";
import { Plus, X } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Combobox from "@/components/forge-ui/combobox";
import {
  LEVELS,
  ORG_PERMISSIONS,
  byDisplayOrder,
  changeLevel,
  isSensitive,
  levelById,
  levelOf,
  orgPermission,
  shortLabel,
  type LevelChange,
  type LevelId,
} from "@/services/controlPlane/orgPermissions";

import { SensitiveTag } from "./PermissionCheckbox";
import { orgWideBlock, type MemberPanelProps } from "./shared";

const selectClass =
  "w-full rounded-md border border-border bg-background px-2 py-1.5 text-sm text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60 sm:w-56";

export function OrgWideCard(props: MemberPanelProps) {
  const { member, grantable, locked, onSave } = props;
  const headingId = useId();
  const standing = levelOf(member.scopes);
  const scopesKey = JSON.stringify([...member.scopes].sort());
  const [pending, setPending] = useState<{ to: LevelId; change: LevelChange; scopesKey: string } | null>(null);

  // A confirmation only authorizes the changes shown for its original scopes.
  // Invalidate during render so no stale confirmation can be committed or saved.
  if (pending && pending.scopesKey !== scopesKey) {
    setPending(null);
  }

  const save = (scopes: string[]) => onSave({ scopes, environmentGrants: member.environmentGrants });

  const offered = LEVELS.filter((l) => l.id === standing.id || l.scopes.every((s) => grantable.includes(s)));
  // A level left out says why: the permissions in it the caller lacks.
  const withheld = LEVELS.filter((l) => !offered.includes(l));
  const lacking = byDisplayOrder([...new Set(withheld.flatMap((l) => l.scopes.filter((s) => !grantable.includes(s))))]);
  const pickLevel = (to: LevelId) => {
    const change = changeLevel(member.scopes, to);
    if (change.removed.length > 0) {
      setPending({ to, change, scopesKey });
      return;
    }
    setPending(null);
    save(change.next);
  };

  const addable = ORG_PERMISSIONS.filter((p) => !member.scopes.includes(p.scope)).map((p) => {
    const blocked = orgWideBlock(props, p.scope);
    return {
      value: p.scope,
      label: p.short,
      description: blocked ?? `${p.scope}${p.sensitive ? " · sensitive" : ""}`,
      group: p.group,
      disabled: blocked !== null,
      keywords: [p.label],
    };
  });

  return (
    <section aria-labelledby={headingId} className="rounded-xl border border-border/60 bg-background p-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div className="min-w-0">
          <h4 id={headingId} className="text-ui font-semibold text-foreground">
            Everywhere in the org
          </h4>
          <p className="text-sm text-muted-foreground">{standing.description}</p>
        </div>
        <select
          aria-label={`Org-wide level for ${member.email}`}
          title={locked ?? undefined}
          className={selectClass}
          value={pending?.to ?? standing.id}
          disabled={locked !== null}
          onChange={(e) => pickLevel(e.target.value as LevelId)}
        >
          {standing.id === "custom" && (
            <option value="custom" disabled>
              Custom
            </option>
          )}
          {offered.map((l) => (
            // From custom, "No org-wide access" swaps nothing out (the
            // extras are everything), so it is not a choice: clearing them
            // is their × below.
            <option key={l.id} value={l.id} disabled={l.id !== standing.id && changesNothing(member.scopes, l.id)}>
              {l.name}
            </option>
          ))}
        </select>
      </div>

      {locked === null && withheld.length > 0 && (
        <p className="mt-2 text-xs text-muted-foreground" data-testid="permissions-level-withheld">
          {withheld.map((l) => l.name).join(" and ")} {withheld.length === 1 ? "isn't" : "aren't"} offered: you can only
          grant what you hold, and you don&apos;t hold{" "}
          {lacking.map((s, i) => (
            <span key={s}>
              {i > 0 && ", "}
              {shortLabel(s)} (<span className="font-mono">{s}</span>)
            </span>
          ))}
          . Permissions you do hold can still be added one at a time.
        </p>
      )}

      {pending && (
        <div
          role="group"
          aria-label="Confirm level change"
          className="mt-3 space-y-2 rounded-md border border-border bg-card p-3 text-sm"
          data-testid="permissions-level-confirm"
        >
          <p className="text-foreground">
            Change {member.email} from {standing.name} to {levelById(pending.to).name}?
          </p>
          <ScopeList title="Removes" scopes={pending.change.removed} />
          {pending.change.added.length > 0 && <ScopeList title="Adds" scopes={pending.change.added} />}
          <p className="text-xs text-muted-foreground">Permissions held only on one app or environment are not changed.</p>
          <div className="flex gap-2">
            <Button
              size="sm"
              variant="primary"
              onClick={() => {
                const next = pending.change.next;
                setPending(null);
                save(next);
              }}
            >
              Change level
            </Button>
            <Button size="sm" variant="outline" onClick={() => setPending(null)}>
              Cancel
            </Button>
          </div>
        </div>
      )}

      <div className="mt-3 flex flex-wrap items-center gap-1.5" data-testid="permissions-also-allowed">
        <span className="text-sm text-muted-foreground">{standing.id === "custom" ? "Allowed:" : "Also allowed:"}</span>
        {standing.extras.length === 0 && <span className="text-sm text-muted-foreground">nothing more</span>}
        {standing.extras.map((scope) => (
          <span
            key={scope}
            className="inline-flex items-center gap-1 rounded-full border border-border bg-card py-0.5 pl-2.5 pr-1 text-sm text-foreground"
            title={orgPermission(scope)?.label ?? `${scope}: not a permission this page knows. It is kept when you save.`}
          >
            {shortLabel(scope)}
            {isSensitive(scope) && <SensitiveTag />}
            <button
              type="button"
              aria-label={`Remove ${shortLabel(scope)} (${scope}) from ${member.email}`}
              disabled={locked !== null}
              onClick={() => save(member.scopes.filter((s) => s !== scope))}
              className="inline-flex h-5 w-5 items-center justify-center rounded-full text-muted-foreground hover:bg-foreground/5 hover:text-foreground disabled:opacity-50"
            >
              <X className="h-3 w-3" aria-hidden="true" />
            </button>
          </span>
        ))}
        {locked === null && addable.length > 0 && (
          <Combobox
            options={addable}
            value={null}
            onChange={(scope) => scope && save([...member.scopes, scope])}
            searchPlaceholder="Find a permission"
            aria-label={`Allow ${member.email} more, org-wide`}
            panelClassName="w-80"
            trigger={({ selected: _selected, open: _open, ...t }) => (
              <button
                type="button"
                {...t}
                className="inline-flex items-center gap-1 rounded-full border border-dashed border-border px-2.5 py-0.5 text-sm text-foreground hover:bg-foreground/5"
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                Add
              </button>
            )}
          />
        )}
      </div>
    </section>
  );
}

function changesNothing(scopes: string[], to: LevelId): boolean {
  const change = changeLevel(scopes, to);
  return change.added.length === 0 && change.removed.length === 0;
}

function ScopeList({ title, scopes }: { title: string; scopes: string[] }) {
  return (
    <div>
      <p className="text-xs font-medium text-muted-foreground">{title}</p>
      <ul className="mt-1 space-y-0.5">
        {scopes.map((s) => (
          <li key={s} className="flex flex-wrap items-center gap-1.5 text-sm text-foreground">
            {shortLabel(s)} <span className="font-mono text-xs text-muted-foreground">{s}</span>
            {isSensitive(s) && <SensitiveTag />}
          </li>
        ))}
      </ul>
    </div>
  );
}
