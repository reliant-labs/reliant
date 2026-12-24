/**
 * "Extra access by app": a row per environment where the member holds a grant
 * bound to it, by app, then environment. What a row ADDS is what the member
 * holds there beyond org-wide; a row whose grants org-wide already covers
 * says so ("Same as org-wide") rather than hiding a stored grant that a later
 * org-wide change would make matter.
 *
 * Several apps each have a `dev`, so a row always names its app. An
 * environment with no app recorded (and every one from a server older than
 * GrantEnvironment.project) sits under "No app recorded"; local environments
 * (`forge env up` on someone's machine) fold into their own list, since an org
 * gathers one per developer.
 *
 * "Add app or environment" searches by app name and opens the new row's
 * permissions; the row is saved only once a permission is ticked.
 */

import { useId, useMemo, useState } from "react";
import { ChevronDown, ChevronRight, Lock, Plus, X } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Combobox, { type ComboboxOption } from "@/components/forge-ui/combobox";
import Tag from "@/components/forge-ui/tag";
import { cn } from "@/lib/utils";
import type { GrantEnvironment } from "@/services/controlPlane/memberPermissions";
import {
  NO_APP,
  appName,
  boundScopes,
  byDisplayOrder,
  envExtras,
  envLabel,
  isLocal,
  isSensitive,
  levelOf,
  orgPermission,
  shortLabel,
} from "@/services/controlPlane/orgPermissions";

import { PermissionCheckbox, SensitiveTag } from "./PermissionCheckbox";
import { envBlock, toggled, withEnvScopes, type MemberPanelProps } from "./shared";

// App and environment stacked in one column: Settings is one narrow column
// (SettingsContent), and a name cut to "pr…" says nothing. Below md the
// access and what it adds wrap under the name.
const ROW_GRID =
  "grid grid-cols-[minmax(0,1fr)_2rem] gap-x-3 gap-y-1.5 md:grid-cols-[minmax(0,1fr)_10rem_minmax(0,1.3fr)_2rem] md:items-center";

/** By app, the environments of no app last, then by name: the server's order, kept for an older one. */
function byAppThenName(a: GrantEnvironment, b: GrantEnvironment): number {
  if (!a.project !== !b.project) return a.project ? -1 : 1;
  return a.project.localeCompare(b.project) || a.name.localeCompare(b.name);
}

export function EnvironmentAccess(props: MemberPanelProps) {
  const { member, environments, locked, onSave } = props;
  const headingId = useId();
  // Added, and not saved yet: shown until a permission is ticked or it is removed.
  const [added, setAdded] = useState<string[]>([]);
  const [open, setOpen] = useState<string | null>(null);
  const [localOpen, setLocalOpen] = useState(false);

  const sorted = useMemo(() => [...environments].sort(byAppThenName), [environments]);
  const shown = sorted.filter((e) => boundScopes(member, e.id).length > 0 || added.includes(e.id) || open === e.id);
  const deployed = shown.filter((e) => !isLocal(e));
  const local = shown.filter(isLocal);

  const addOptions: ComboboxOption[] = sorted
    .filter((e) => !shown.includes(e))
    .map((e) => ({
      value: e.id,
      label: e.name,
      group: isLocal(e) ? "Local dev environments" : appName(e),
      description: isLocal(e) ? `Local dev environment${e.project ? ` of ${e.project}` : ""}` : e.kind === "preview" ? "Preview" : undefined,
      keywords: [e.project, appName(e)],
    }));

  const addEnvironment = (envId: string | null) => {
    if (!envId) return;
    setAdded((a) => [...a, envId]);
    setOpen(envId);
    if (environments.find((e) => e.id === envId && isLocal(e))) setLocalOpen(true);
  };

  const removeRow = (env: GrantEnvironment) => {
    setAdded((a) => a.filter((id) => id !== env.id));
    if (open === env.id) setOpen(null);
    if (boundScopes(member, env.id).length > 0) {
      onSave({ scopes: member.scopes, environmentGrants: member.environmentGrants.filter((g) => g.environmentId !== env.id) });
    }
  };

  const rowProps = {
    ...props,
    onToggleOpen: (envId: string) => setOpen((o) => (o === envId ? null : envId)),
    onRemove: removeRow,
    onToggle: (env: GrantEnvironment, scope: string) =>
      onSave({
        scopes: member.scopes,
        environmentGrants: withEnvScopes(member, env.id, toggled(boundScopes(member, env.id), scope)),
      }),
  };

  return (
    <section aria-labelledby={headingId} className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 id={headingId} className="text-ui font-semibold text-foreground">
          Extra access by app
        </h4>
        {locked === null && environments.length > 0 && (
          <Combobox
            options={addOptions}
            value={null}
            onChange={addEnvironment}
            searchPlaceholder="Search apps and environments"
            emptyMessage="Every environment already has a row."
            aria-label={`Add an app or environment for ${member.email}`}
            align="right"
            panelClassName="w-80"
            trigger={({ selected: _selected, open: _open, ...t }) => (
              <Button {...t} variant="outline" size="sm" leftIcon={<Plus />}>
                Add app or environment
              </Button>
            )}
          />
        )}
      </div>

      {environments.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          Once your organization has an environment, you can grant a permission on it alone here.
        </p>
      ) : deployed.length === 0 && local.length === 0 ? (
        <p className="text-sm text-muted-foreground" data-testid="permissions-no-extra-access">
          None: {member.email} has the same access in every app.
        </p>
      ) : (
        <div className="rounded-xl border border-border/60 bg-background">
          <div
            aria-hidden="true"
            className={cn(ROW_GRID, "hidden border-b border-border/60 px-3 py-2 text-xs font-medium text-muted-foreground md:grid")}
          >
            <span>App and environment</span>
            <span>Access</span>
            <span>Adds</span>
            <span />
          </div>
          {deployed.length > 0 && (
            <ul aria-label="Environments with extra access" className="divide-y divide-border-subtle">
              {deployed.map((env) => (
                <EnvironmentRow key={env.id} env={env} expanded={open === env.id} {...rowProps} />
              ))}
            </ul>
          )}
          {local.length > 0 && (
            <div className={cn(deployed.length > 0 && "border-t border-border/60")}>
              <button
                type="button"
                aria-expanded={localOpen}
                onClick={() => setLocalOpen((o) => !o)}
                className="flex w-full items-center gap-1.5 px-3 py-2 text-left text-sm text-muted-foreground hover:text-foreground"
              >
                {localOpen ? <ChevronDown className="h-4 w-4" aria-hidden="true" /> : <ChevronRight className="h-4 w-4" aria-hidden="true" />}
                Local dev environments ({local.length})
              </button>
              {localOpen && (
                <ul aria-label="Local dev environments with extra access" className="divide-y divide-border-subtle border-t border-border-subtle">
                  {local.map((env) => (
                    <EnvironmentRow key={env.id} env={env} expanded={open === env.id} {...rowProps} />
                  ))}
                </ul>
              )}
            </div>
          )}
        </div>
      )}
    </section>
  );
}

function EnvironmentRow({
  env,
  expanded,
  member,
  environmentScopes,
  locked,
  onToggleOpen,
  onToggle,
  onRemove,
}: MemberPanelProps & {
  env: GrantEnvironment;
  expanded: boolean;
  onToggleOpen: (envId: string) => void;
  onToggle: (env: GrantEnvironment, scope: string) => void;
  onRemove: (env: GrantEnvironment) => void;
}) {
  const editorId = useId();
  const extras = envExtras(member, env.id);
  const standing = levelOf(member.scopes);
  const access =
    extras.length === 0
      ? "Same as org-wide"
      : standing.id === "none" || standing.id === "custom"
        ? `${extras.length} here only`
        : `${standing.name} + ${extras.length}`;
  const where = envLabel(env);
  // Unknown bound scopes stay listed too: they are kept on every save.
  const choices = byDisplayOrder([...new Set([...environmentScopes, ...boundScopes(member, env.id)])]);

  return (
    <li data-testid={`permissions-env-${env.id}`}>
      <div className={cn(ROW_GRID, "px-3 py-2.5")}>
        <span className="min-w-0">
          <span className={cn("block truncate text-sm", env.project ? "font-medium text-foreground" : "text-muted-foreground")}>
            {env.project || NO_APP}
          </span>
          <span className="flex min-w-0 flex-wrap items-center gap-1.5 text-sm text-foreground">
            <span className="break-all">{env.name}</span>
            {env.protected && (
              <Tag icon={<Lock className="h-3 w-3" aria-hidden="true" />} title="Protected environment: changing its secrets needs a step-up confirmation.">
                protected
              </Tag>
            )}
            {env.kind === "preview" && <Tag>preview</Tag>}
          </span>
        </span>
        <span className="col-span-2 row-start-2 md:col-span-1 md:row-start-auto">
          <button
            type="button"
            aria-expanded={expanded}
            aria-controls={editorId}
            aria-label={`Access on ${where} for ${member.email}: ${access}`}
            onClick={() => onToggleOpen(env.id)}
            className="inline-flex w-full max-w-[16rem] items-center justify-between gap-2 whitespace-nowrap rounded-md md:max-w-none border border-border bg-card px-2.5 py-1 text-sm text-foreground hover:bg-foreground/5"
          >
            <span className={cn(extras.length === 0 && "text-muted-foreground")}>{access}</span>
            <ChevronDown className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          </button>
        </span>
        <span className="col-span-2 row-start-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted-foreground md:col-span-1 md:row-start-auto">
          {extras.map((s) => (
            <span key={s} className="inline-flex items-center gap-1" title={orgPermission(s)?.label ?? s}>
              {shortLabel(s)}
              {isSensitive(s) && <SensitiveTag />}
            </span>
          ))}
        </span>
        <span className="col-start-2 row-start-1 flex justify-end md:col-start-4">
          {locked === null && (
            <Button
              variant="ghost"
              size="xs"
              icon={<X />}
              aria-label={`Remove extra access on ${where} for ${member.email}`}
              onClick={() => onRemove(env)}
            />
          )}
        </span>
      </div>
      {expanded && (
        <div id={editorId} className="border-t border-border-subtle px-3 pb-3 pt-2">
          <p className="mb-1.5 text-xs text-muted-foreground">
            On {where} only. A permission held everywhere in the org is ticked here and changed above.
          </p>
          <div className="grid gap-x-4 sm:grid-cols-2">
            {choices.map((scope) => (
              <PermissionCheckbox
                key={scope}
                scope={scope}
                label={`${member.email} on ${where}: ${scope}`}
                checked={member.scopes.includes(scope) || boundScopes(member, env.id).includes(scope)}
                blockedBy={envBlock({ locked, member }, env, scope)}
                onToggle={() => onToggle(env, scope)}
              />
            ))}
          </div>
        </div>
      )}
    </li>
  );
}
