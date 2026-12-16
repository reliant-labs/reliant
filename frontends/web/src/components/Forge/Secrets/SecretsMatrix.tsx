// Copyright (c) 2025 Reliant Labs

import { useQueries } from "@tanstack/react-query";
import Card from "@/components/forge-ui/card";
import { STACK } from "@/components/forge-ui/data_table";
import Link from "@/components/forge-ui/link";
import { cn } from "@/lib/utils";
import { managedSecretsOf, managedSecretsQueryOptions, useEnvironmentShapes, type EnvironmentShapeEntry, type ManagedSecrets } from "@/hooks/forge-queries";
import { collidingNames, isMergedEnvId, useAppSet } from "@/hooks/appSet";
import { CONTROL_PLANE_API_URL } from "@/services/controlPlane/config";
import type { RosterEnv } from "@/services/forge/roster";
import { availabilityExplanation, managedSecretState, normalizeEndpoint, type ManagedSecretSummary, type ManagedStoreTarget } from "@/services/forge/secretStore";
import { Ago } from "../Releases/releaseParts";

/** Where an environment's managed store is read: its control-plane row (`environmentId`), else why it cannot be. */
export function managedStoreTargetOf(environmentId: string | null): ManagedStoreTarget {
  if (!CONTROL_PLANE_API_URL) return { kind: "none", availability: "no-control-plane" };
  return environmentId ? { kind: "lookup", environmentId, endpoint: normalizeEndpoint(CONTROL_PLANE_API_URL) } : { kind: "none", availability: "provider-unknown" };
}

/** One environment's listing as the matrix reads it (managedSecretsOf over the query). */
export interface SecretListing {
  isLoading: boolean;
  isFetching: boolean;
  data?: ManagedSecrets;
}

/** The status words of one secret in one environment: its listing and its declared shape joined. Unknown is not unset. */
export function secretCellStatus(listing: SecretListing, shape: EnvironmentShapeEntry | undefined, name: string): { status: string; summary: ManagedSecretSummary | undefined } {
  // Cached names keep the comparison stable, but their old status
  // and timestamp are not authoritative while a refresh is pending.
  const summary = listing.isFetching ? undefined : listing.data?.secrets.find((secret) => secret.name === name);
  const declared = shape?.shape?.secrets.find((secret) => secret.name === name);
  const readable = listing.data?.availability === "available";
  const provider = declared?.provider;
  const status = listing.isLoading || shape?.isLoading ? "Loading…"
    : listing.isFetching ? "Refreshing…"
    : declared && provider && provider !== "hosted" ? (provider === "file" || provider === "rendered" ? "Local file store" : "External store")
    : summary ? ({ set: "Set", deleted: "Deleted", destroyed: "Destroyed", tombstoned: "No versions" }[managedSecretState(summary)])
    : !readable ? "Unknown"
    : declared ? "Not set"
    : shape?.shape ? "Not declared" : "Not in managed store";
  return { status, summary };
}

/** One column's store as the matrix reads it: the environment's own, or over a set one member's of that name. */
interface MatrixCell {
  column: number;
  /** Over a set (hooks/appSet.tsx), the member whose environment it is; undefined for one app. */
  app: string | undefined;
  environmentId: string | null;
}

/** Metadata only. This uses the same listing/cache as the single-environment
 * screen, never version history or a value/reveal endpoint. Unknown is not unset.
 *
 * Over a set of apps an environment is every member's of that name: each
 * member's store is read by its own id, and its secrets are rows of their
 * own, a name two members both use shown as `app/NAME` (as the scoped page
 * names it), the cell of an app without that environment empty. */
export function SecretsMatrix({ envs, secretHref }: {
  envs: RosterEnv[];
  /** A secret's page in `env`; over a set by its owner (`owner`, the member environment id) and bare name. */
  secretHref: (env: string, name?: string, owner?: string) => string;
}) {
  const set = useAppSet();
  const cells = envs.flatMap((env, column): MatrixCell[] => {
    const id = env.live?.id ?? null;
    if (!set || !id || !isMergedEnvId(id)) return [{ column, app: undefined, environmentId: id }];
    return (set.membersOfEnv.get(id) ?? []).map((member) => ({ column, app: member.project, environmentId: member.id }));
  });
  const targets = cells.map((cell) => managedStoreTargetOf(cell.environmentId));
  const listings = useQueries({ queries: cells.map((cell, i) => managedSecretsQueryOptions(envs[cell.column]!.name, targets[i]!)) })
    .map((query, i) => ({ ...query, data: managedSecretsOf(query, envs[cells[i]!.column]!.name, targets[i]!) }));
  // Each environment's declared secrets come from its declared shape, fetched
  // per environment: the roster row carries only whether one exists.
  const shapes = useEnvironmentShapes(cells.map((cell) => cell.environmentId ?? ""));
  const shapeOf = (cell: MatrixCell) => (cell.environmentId ? shapes.get(cell.environmentId) : undefined);
  const named = cells.flatMap((cell, i) => [
    ...(shapeOf(cell)?.shape?.secrets.map((secret) => secret.name) ?? []),
    ...(listings[i]!.data?.secrets.map((secret) => secret.name) ?? []),
  ].map((name) => ({ app: cell.app, name })));
  const colliding = collidingNames(named, (item) => item.app, (item) => item.name);
  const shownOf = (app: string | undefined, name: string) => (app && colliding.has(name) ? `${app}/${name}` : name);
  const rows = [...new Map(named.map((item) => [shownOf(item.app, item.name), item])).entries()]
    .map(([shown, item]) => ({ shown, ...item }))
    .sort((a, b) => (a.shown < b.shown ? -1 : a.shown > b.shown ? 1 : 0));
  // A column's lead listing (one app's, or its first member's): what its header says of availability.
  const columnListing = (column: number) => listings[cells.findIndex((cell) => cell.column === column)];

  if (!envs.length) return <Card>No environments yet. Register an environment to see its secret metadata.</Card>;
  return (
    <div className="space-y-3" data-testid="secrets-matrix">
      <p className="text-sm text-ink-muted">Compare secret names and status across environments. Values are never fetched. Open a cell to manage that secret.</p>
      <Card padding="none" className="overflow-hidden">
        <div className="overflow-x-auto">
          {/* Not a DataTable: each column header is a control (the environment's
              link, its availability). It stacks on a phone with DataTable's STACK
              classes: the secret leads its card, a line per environment. */}
          <table className={cn("w-full border-collapse text-sm", STACK.table)} aria-label="Secrets by environment">
            <thead className={STACK.head}><tr className="border-b border-border">
              <th scope="col" className="px-4 py-3 text-left font-medium text-ink">Secret</th>
              {envs.map((env, i) => {
                const listing = columnListing(i);
                const note = listing.isLoading ? "Loading…" : listing.isFetching ? "Refreshing…" : listing.data?.availability === "available" ? null
                  : availabilityExplanation(listing.data?.availability ?? "unreachable");
                return <th key={env.name} scope="col" className="min-w-40 px-4 py-3 text-left font-medium text-ink">
                  <Link href={secretHref(env.name)} className="hover:underline">{env.name}</Link>
                  {note && <div className="mt-1 max-w-60 text-xs font-normal text-ink-muted">{note}</div>}
                </th>;
              })}
            </tr></thead>
            <tbody className={STACK.body}>
              {rows.map(({ shown, app, name }) => <tr key={shown} className={cn("border-b border-border/60 last:border-0", STACK.row)}>
                <th scope="row" className={cn("px-4 py-3 text-left font-mono font-normal text-ink", STACK.cell, STACK.title)}>{shown}</th>
                {envs.map((env, column) => {
                  const at = cells.findIndex((cell) => cell.column === column && cell.app === app);
                  if (at < 0) {
                    return <td key={env.name} data-label={env.name} className={cn("px-4 py-3 text-xs text-ink-muted", STACK.cell, STACK.labelled)} aria-label={`${shown} in ${env.name}: no such environment`}>
                      <span aria-hidden="true">—</span>
                    </td>;
                  }
                  const { status, summary } = secretCellStatus(listings[at]!, shapeOf(cells[at]!), name);
                  // Over a set, linked by (member environment, bare name): the environment's own page
                  // qualifies names among ITS members only, so this row's shown name need not be its.
                  const owner = cells[at]!.app ? cells[at]!.environmentId : null;
                  const target = owner ? secretHref(env.name, name, owner) : secretHref(env.name, shown);
                  return <td key={env.name} data-label={env.name} className={cn("px-4 py-3 text-xs text-ink-muted", STACK.cell, STACK.labelled)}>
                    <Link href={target} className="inline-flex flex-col gap-1 hover:text-ink hover:underline" aria-label={`${shown} in ${env.name}: ${status}`}>
                      <span>{status}</span>
                      {summary?.updatedAt && <Ago at={summary.updatedAt} />}
                    </Link>
                  </td>;
                })}
              </tr>)}
              {!rows.length && <tr><td colSpan={envs.length + 1} className="px-4 py-6 text-ink-muted">
                {listings.some((listing) => listing.isLoading) ? "Loading secret metadata…"
                  : listings.some((listing) => listing.isFetching) ? "Refreshing secret metadata…"
                  : listings.every((listing) => listing.data?.availability === "available") ? "No secrets declared or stored in these environments."
                  : "No secret names could be listed. Some environments are unavailable; this does not mean their secrets are unset."}
              </td></tr>}
            </tbody>
          </table>
        </div>
      </Card>
    </div>
  );
}
