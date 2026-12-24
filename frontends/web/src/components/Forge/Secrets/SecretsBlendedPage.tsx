// Copyright (c) 2026 Reliant Labs

/**
 * SECRETS ACROSS SEVERAL APPS, BLENDED (dev-docs/design/group-console.md):
 * the console's blended page for `secrets`. One table of every shown app's
 * secrets in the chosen environment (strict: an app without it is named in
 * the notes; `all` lists each long-lived environment's), each row tagged
 * with its app, the declared-but-unset ones first: the rows that stop a
 * deploy.
 *
 * Metadata only, as the one-app matrix (SecretsMatrix.tsx): each
 * environment's managed-store listing and declared shape, joined per name
 * (secretCellStatus), the same cache entries the one-app page reads. Values
 * are never fetched. A row opens that secret on its app's Secrets page;
 * "Add secret" asks which app, then opens that app's Secrets page in the
 * environment, where its add flow (and the step-up a protected environment
 * asks for) lives.
 */

import { useQueries } from "@tanstack/react-query";
import { Plus } from "lucide-react";

import Link from "@/components/forge-ui/link";
import Status, { type StatusTone } from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import { managedSecretsOf, managedSecretsQueryOptions, useEnvironmentShapes } from "@/hooks/forge-queries";
import { availabilityExplanation, type ManagedSecretSummary } from "@/services/forge/secretStore";
import { cn } from "@/lib/utils";

import { AppTag, BlendHeader, blendTagged, useBlendScope, type BlendedApp, type BlendedPageProps } from "../Console/blend";
import { ENV_ALL } from "../Console/envScope";
import { consolePath, withSearch } from "../Console/paths";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { Ago } from "../Releases/releaseParts";
import { ChooseAppMenu } from "./ChooseAppMenu";
import { managedStoreTargetOf, secretCellStatus } from "./SecretsMatrix";

export interface BlendedSecretRow {
  app: BlendedApp;
  envName: string;
  name: string;
  status: string;
  summary: ManagedSecretSummary | undefined;
}

const STATUS_TONE: Record<string, StatusTone> = { Set: "success", "Not set": "warning", Deleted: "danger", Destroyed: "danger" };
/** Declared and unset first (it stops a deploy), then deleted or destroyed, then the rest. */
const STATUS_RANK: Record<string, number> = { "Not set": 0, Deleted: 1, Destroyed: 1 };

const TH = "h-9 px-3 text-left text-meta font-medium text-ink-muted whitespace-nowrap";
const TD = "h-11 px-3 align-middle text-ui whitespace-nowrap";

export function SecretsBlendedPage({ apps, mode }: BlendedPageProps) {
  const scope = useBlendScope({ apps, mode });
  const tagged = blendTagged(scope);
  const lock = useObsReadOnly();
  const all = scope.env === ENV_ALL;
  const pairs = scope.shown.flatMap((app) => app.envs.map((env) => ({ app, env, target: managedStoreTargetOf(env.id) })));
  const listings = useQueries({ queries: pairs.map(({ env, target }) => managedSecretsQueryOptions(env.name, target)) }).map((query, i) => ({
    ...query,
    data: managedSecretsOf(query, pairs[i].env.name, pairs[i].target),
  }));
  const shapes = useEnvironmentShapes(pairs.map(({ env }) => env.id));
  const rows: BlendedSecretRow[] = pairs.flatMap(({ app, env }, i) => {
    const shape = shapes.get(env.id);
    const names = [...new Set([...(shape?.shape?.secrets.map((secret) => secret.name) ?? []), ...(listings[i].data?.secrets.map((secret) => secret.name) ?? [])])].sort();
    return names.map((name) => ({ app, envName: env.name, name, ...secretCellStatus(listings[i], shape, name) }));
  });
  // Stable: equal ranks keep the apps' order, then each environment's names in order.
  rows.sort((a, b) => (STATUS_RANK[a.status] ?? 2) - (STATUS_RANK[b.status] ?? 2));
  const loading = scope.loading || (rows.length === 0 && listings.some((listing) => listing.isLoading));
  const unreadable = pairs.flatMap(({ app, env }, i) => {
    const listing = listings[i];
    if (listing.isLoading || !listing.data || listing.data.availability === "available") return [];
    return [{ key: `${app.key}/${env.name}`, text: `${app.name} ${env.name}: ${availabilityExplanation(listing.data.availability)}` }];
  });
  const unset = rows.filter((row) => row.status === "Not set").length;
  const secretsHref = (app: string, extra: Record<string, unknown> = {}) => withSearch(consolePath(app, { kind: "secrets" }), all ? extra : { env: scope.env, ...extra });

  return (
    <div className="min-w-0 space-y-4" data-testid="secrets-blended">
      <BlendHeader
        title="Secrets"
        scope={scope}
        meta={
          loading ? undefined : (
            <>
              <span className="text-ui text-ink-muted">{`${rows.length} ${rows.length === 1 ? "secret" : "secrets"}`}</span>
              {unset > 0 && <Status tone="warning" label={`${unset} declared and not set`} />}
            </>
          )
        }
        controls={
          <ChooseAppMenu
            label="Add secret"
            apps={scope.shown}
            hrefOf={(app) => secretsHref(app.app)}
            icon={<Plus className="h-3.5 w-3.5" aria-hidden="true" />}
            testId="secrets-blended-add"
            disabled={lock.readOnly}
            title={lock.readOnly ? lock.reason : undefined}
          />
        }
      />
      <p className="text-meta text-ink-muted">Names and status only: values are never fetched. Open a secret to manage it in its app.</p>
      {loading ? (
        <div className="h-40 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading secrets" />
      ) : rows.length === 0 ? (
        <p className="rounded-xl border border-dashed border-border px-4 py-6 text-ui text-ink-muted" data-testid="secrets-blended-empty">
          {scope.shown.length === 0 ? "None of these apps is deployed in this environment." : "No secrets declared or stored in these apps here."}
        </p>
      ) : (
        <div className="overflow-x-auto rounded-xl border border-border bg-surface" data-testid="secrets-blended-table">
          <table className="w-full min-w-[40rem] border-collapse" aria-label="Secrets across apps">
            <thead>
              <tr className="border-b border-border">
                {tagged && <th className={TH}>App</th>}
                <th className={TH}>Secret</th>
                {all && <th className={TH}>Environment</th>}
                <th className={TH}>Status</th>
                <th className={TH}>Updated</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={`${row.app.key}/${row.envName}/${row.name}`} className="border-b border-border-subtle last:border-b-0 hover:bg-ink/5" data-testid={`secrets-row-${row.app.app}-${row.envName}-${row.name}`}>
                  {tagged && (
                    <td className={TD}>
                      <AppTag app={row.app} href={secretsHref(row.app.app)} />
                    </td>
                  )}
                  <td className={cn(TD, "font-mono")}>
                    <Link href={withSearch(consolePath(row.app.app, { kind: "secrets" }), { env: row.envName, secret: row.name })} className="no-color text-ink hover:underline">
                      {row.name}
                    </Link>
                  </td>
                  {all && (
                    <td className={TD}>
                      <Tag>{row.envName}</Tag>
                    </td>
                  )}
                  <td className={TD}>
                    <Status tone={STATUS_TONE[row.status] ?? "neutral"} label={row.status} />
                  </td>
                  <td className={cn(TD, "text-meta text-ink-muted")}>{row.summary?.updatedAt ? <Ago at={row.summary.updatedAt} /> : "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {unreadable.length > 0 && (
        <ul className="space-y-1 text-meta text-ink-muted" data-testid="secrets-blended-unreadable">
          {unreadable.map((note) => (
            <li key={note.key}>{note.text}</li>
          ))}
        </ul>
      )}
    </div>
  );
}
