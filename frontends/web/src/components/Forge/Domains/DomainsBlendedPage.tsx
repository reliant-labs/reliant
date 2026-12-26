// Copyright (c) 2026 Reliant Labs

/**
 * CUSTOM DOMAINS ACROSS SEVERAL APPS, BLENDED (dev-docs/design/group-console.md):
 * the console's blended page for `domains`. ONE read, the org's domains
 * (ListDomains, as the one-app page makes), held to the domains bound to an
 * environment of a shown app, each row the one-app page's (DomainRow) tagged
 * with the app it serves, the ones needing someone first (failed, in
 * conflict, stuck; then still converging; then live). A row opens to the
 * domain's detail and actions, as on the one-app page; re-binding it, and
 * adding a domain, are the app's own page (they pick among its environments).
 *
 * Like the one-app page, it does not narrow to the top bar's environment: a
 * domain outlives the environment it points at today. The org's unbound
 * domains, which serve no app, are named below the list.
 */

import { useState } from "react";
import { Globe, Plus } from "lucide-react";

import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import Tag from "@/components/forge-ui/tag";
import { useApps } from "@/hooks/apps-queries";
import { useForgeDomains, useRemoveDomain, useUnbindDomain, useVerifyDomain } from "@/hooks/forge-domain-queries";
import { DOMAIN_AVAILABILITY_EXPLANATIONS, boundTo, domainIsStuck, type ForgeDomain } from "@/services/forge/domains";

import { AppTag, BlendHeader, blendApps, blendTagged, useBlendScope, useOpenOneApp, type BlendScope, type BlendedApp, type BlendedPageProps } from "../Console/blend";
import { AddWithAgent } from "../Console/blend/AddWithAgent";
import { BlendAppLines } from "../Console/blend/AppLines";
import { ENV_ALL } from "../Console/envScope";
import { consolePath } from "../Console/paths";
import { GettingStarted } from "../GettingStarted";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { ChooseAppMenu } from "../Secrets/ChooseAppMenu";
import { DomainDetail } from "./DomainDetail";
import { CUSTOM_DOMAINS_DOCS_URL, DomainRow } from "./ForgeDomainsPage";

export interface BlendedDomain {
  app: BlendedApp;
  envName: string;
  domain: ForgeDomain;
}

/** How much a domain needs someone: failed or in conflict, stuck, still converging, live. */
function attentionRank(domain: ForgeDomain): number {
  if (domain.state === "failed" || domain.state === "conflict") return 0;
  if (domainIsStuck(domain)) return 1;
  if (domain.state === "live") return 3;
  return 2;
}

/** The domains bound to an environment of one of `apps`, each with the app it serves, the ones needing someone first. */
export function domainsOfApps(domains: readonly ForgeDomain[], apps: readonly BlendedApp[]): BlendedDomain[] {
  const owner = new Map<string, { app: BlendedApp; envName: string }>();
  for (const app of apps) for (const env of app.summary?.envs ?? []) owner.set(env.id, { app, envName: env.name });
  const order = new Map(apps.map((app, index) => [app.key, index]));
  return domains
    .flatMap((domain) => {
      const served = domain.binding ? owner.get(domain.binding.environmentId) : undefined;
      return served ? [{ ...served, domain }] : [];
    })
    .sort(
      (a, b) =>
        attentionRank(a.domain) - attentionRank(b.domain) || (order.get(a.app.key) ?? 0) - (order.get(b.app.key) ?? 0) || a.domain.hostname.localeCompare(b.domain.hostname),
    );
}

/** What an app no custom domain serves has, in a few words: the environments one could point at. */
export function domainsFacts(app: Pick<BlendedApp, "summary">): string {
  const names = (app.summary?.envs ?? []).filter((env) => !env.preview).map((env) => env.name);
  if (names.length === 0) return "No custom domain";
  const list = names.length === 1 ? names[0] : `${names.slice(0, -1).join(", ")} or ${names[names.length - 1]}`;
  return `No custom domain on ${list}`;
}

export function DomainsBlendedPage({ apps, mode }: BlendedPageProps) {
  const chosen = useBlendScope({ apps, mode });
  const { apps: summaries } = useApps();
  // Every app with an environment, whatever the top bar's: a domain outlives the environment it points at.
  const scope: BlendScope = { ...chosen, env: ENV_ALL, ...blendApps(chosen.all, chosen.loading ? undefined : summaries, ENV_ALL, chosen.only) };
  const openOneApp = useOpenOneApp();
  const lock = useObsReadOnly();
  const { data, isLoading } = useForgeDomains();
  const unbind = useUnbindDomain();
  const remove = useRemoveDomain();
  const verify = useVerifyDomain();
  const [expanded, setExpanded] = useState<string | null>(null);
  const [removing, setRemoving] = useState<ForgeDomain | null>(null);

  const all = data?.domains ?? [];
  const rows = domainsOfApps(all, scope.shown);
  const unbound = all.filter((domain) => !domain.binding);
  const availability = data?.availability ?? "available";
  const envNameFor = (environmentId: string) => rows.find((row) => row.domain.binding?.environmentId === environmentId)?.envName ?? environmentId;
  const loading = scope.loading || (isLoading && all.length === 0);
  const tagged = blendTagged(scope);

  return (
    <div className="min-w-0 space-y-4" data-testid="domains-blended">
      <BlendHeader
        title="Custom domains"
        scope={scope}
        meta={loading ? undefined : <span className="text-ui text-ink-muted">{`${rows.length} ${rows.length === 1 ? "domain" : "domains"}`}</span>}
        controls={
          <ChooseAppMenu
            label="Add domain"
            apps={scope.shown}
            hrefOf={(app) => consolePath(app.app, { kind: "domains" })}
            icon={<Plus className="h-4 w-4" aria-hidden="true" />}
            testId="domains-blended-add"
            disabled={lock.readOnly}
            title={lock.readOnly ? lock.reason : undefined}
          />
        }
      />
      {availability !== "available" ? (
        <div className="rounded-xl border border-border bg-surface p-4">
          <p className="text-ui text-ink">{DOMAIN_AVAILABILITY_EXPLANATIONS[availability]}</p>
          {availability === "unreachable" && data?.detail && <p className="mt-1 text-meta text-ink-muted">{data.detail}</p>}
        </div>
      ) : loading ? (
        <div className="h-32 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading domains" />
      ) : rows.length === 0 ? (
        <>
          <GettingStarted
            icon={<Globe />}
            title={scope.shown.length === 1 ? `No custom domain serves ${scope.shown[0].name} yet` : "No custom domain serves these apps yet"}
            about="Serve an app on a hostname you own: add it, publish the DNS records it asks for, and it is live with HTTPS once they verify."
            // The header's Add domain is the page's one primary action; the agent is the other way to it.
            agent={scope.shown.length > 0 && !lock.readOnly ? <AddWithAgent resource="domain" env={null} apps={scope.shown} variant="outline" /> : undefined}
            projectCta={false}
            docs={{ href: CUSTOM_DOMAINS_DOCS_URL, label: "How custom domains work" }}
            testId="domains-blended-empty"
          />
          <BlendAppLines
            title="In each app"
            lines={scope.shown.map((app) => ({ app, facts: domainsFacts(app) }))}
            href={(app) => consolePath(app.app, { kind: "domains" })}
            linkLabel="Domains page"
            testId="domains-blended-apps"
          />
        </>
      ) : (
        <ul className="flex flex-col gap-2" aria-label="Custom domains">
          {rows.map(({ app, envName, domain }) => {
            const open = expanded === domain.id;
            const binding = domain.binding!;
            return (
              <DomainRow
                key={domain.id}
                domain={domain}
                open={open}
                onToggle={() => setExpanded(open ? null : domain.id)}
                lead={
                  // A fixed slot, so every hostname starts at one edge whatever its app's name.
                  tagged ? (
                    <span className="flex w-32 shrink-0">
                      <AppTag app={app} href={consolePath(app.app, { kind: "domains" })} className="max-w-full" />
                    </span>
                  ) : undefined
                }
                testId={`domain-row-${app.app}-${domain.hostname}`}
                binding={binding.redirectTo ? `Redirects to ${binding.redirectTo}` : boundTo(binding, envName)}
              >
                <DomainDetail
                  domain={domain}
                  envNameFor={envNameFor}
                  onVerify={() => verify.mutate({ domainId: domain.id })}
                  // Re-binding picks among the app's environments: its own page's dialog.
                  onRebind={() => openOneApp(consolePath(app.app, { kind: "domains" }))}
                  onUnbind={() => unbind.mutate({ domainId: domain.id })}
                  onRemove={() => setRemoving(domain)}
                  isVerifying={verify.isPending && verify.variables?.domainId === domain.id}
                  actionError={[verify.error, unbind.error].find(Boolean)?.message ?? null}
                />
              </DomainRow>
            );
          })}
        </ul>
      )}
      {!loading && unbound.length > 0 && (
        <p className="flex flex-wrap items-center gap-1.5 text-meta text-ink-muted" data-testid="domains-blended-unbound">
          Bound to no app: {unbound.map((domain) => <Tag key={domain.id}>{domain.hostname}</Tag>)} Bind one from an app&apos;s Domains page.
        </p>
      )}
      <ConfirmationDialog
        open={!!removing}
        title={`Remove ${removing?.hostname ?? ""}?`}
        description="This stops serving the domain and releases the hostname — any organization can then claim it. Its verification and certificate are lost, so re-adding it means publishing DNS and waiting again."
        confirmLabel="Remove domain"
        variant="danger"
        loading={remove.isPending}
        onCancel={() => setRemoving(null)}
        onConfirm={() => {
          if (!removing) return;
          remove.mutate(
            { domainId: removing.id },
            {
              onSuccess: () => {
                setRemoving(null);
                setExpanded(null);
              },
            },
          );
        }}
      />
    </div>
  );
}
