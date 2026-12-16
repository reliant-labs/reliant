// Copyright (c) 2025 Reliant Labs

/**
 * Route component for /forge/p/$project/domains — CUSTOM DOMAINS (Configure › Domains).
 *
 * ── WHY THIS IS A TOP-LEVEL TAB AND NOT PART OF AN ENVIRONMENT PAGE ─────────
 *
 * Every other screen on this surface is organised around an environment,
 * because that is how a reader thinks about deployments. A domain is the one
 * thing here that genuinely is not: it is org-scoped, it has no environment,
 * and it deliberately OUTLIVES the environment it happens to be pointed at
 * today. Filing it under prod would make "move example.com to staging for
 * an hour" look like it belongs to prod, and would hide a claimed-but-unbound
 * domain — which is precisely the state a tenant is stuck in when they need
 * this screen most.
 *
 * ── THE LIST IS THE ORG'S, THE TARGETS ARE THE PROJECT'S ────────────────────
 *
 * ListDomains is org-wide with no project filter, and that is the honest
 * rendering: a second project's domain is still yours, and hiding it would
 * make a hostname look free when adding it would fail. The environments
 * offered as bind TARGETS, though, come from the project in context — that
 * is the list the user is working in.
 *
 * ── THE PAGE MOVES ON ITS OWN ───────────────────────────────────────────────
 *
 * A converging domain is re-read every few seconds (see
 * forge-domain-queries.ts). Nothing here triggers that; the hook decides,
 * from whether anything is actually still converging.
 */

import { useCallback, useMemo, useState, type ReactNode } from "react";
import { Globe, Plus } from "lucide-react";

import { ProjectEmptyCta } from "@/components/EmptyState/ProjectEmptyCta";
import { DeployWithAgentButton } from "@/components/Forge/Observability/AskReliant/AskReliant";

import Button from "@/components/forge-ui/button";
import { ConsolePageHeader } from "../Console/severalSectionContext";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import {
  useAddDomain,
  useBindDomain,
  useForgeDomains,
  useRemoveDomain,
  useUnbindDomain,
  useVerifyDomain,
} from "@/hooks/forge-domain-queries";
import { useCloudEnvStatuses } from "@/hooks/forge-queries";
import { appOfEnvId, canonicalEnvId, collidingNames, expandEnvIds, memberEnv, mergedEnvName, qualify, useAppSet } from "@/hooks/appSet";
import { cn } from "@/lib/utils";
import { cloudRunIdOf } from "@/services/forge/environments";
import type { RosterEnv } from "@/services/forge/roster";
import { hostedWorkloadsOf } from "@/services/forge/topology";
import {
  DOMAIN_AVAILABILITY_EXPLANATIONS,
  bindingSummary,
  domainStatusLine,
  domainTargetsOf,
  type ForgeDomain,
} from "@/services/forge/domains";

import { AppPickerField, useDefaultMember } from "../Console/consoleAppSet";
import { rosterReadFailed, useForgeConsole } from "../Console/consoleContext";
import { AddDomainDialog, type DomainEnvsState, type DomainTargetEnv } from "./AddDomainDialog";
import { DomainDetail } from "./DomainDetail";
import { DomainStateBadge } from "./DomainStateBadge";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { learnUrl } from "@/lib/learnLinks";

/** Where the tenant-facing explanation of all this lives. */
export const CUSTOM_DOMAINS_DOCS_URL = learnUrl("domains");

/**
 * The control-plane id a domain is bound against, for a roster entry, or null
 * when the platform runs nothing there. The roster's `live` row IS the control
 * plane's record of the env, so it stands in for cloudRunIdOf's `cloud` side.
 */
function environmentIdOf(env: RosterEnv): string | null {
  return cloudRunIdOf({ cloud: env.live, forge: env.forge });
}

export function ForgeDomainsPage() {
  // Domains are the ORGANIZATION's, so the top-bar environment scope does not
  // narrow this list: filing a domain under the env it is bound to would hide
  // every claimed-but-unbound domain, the exact state a tenant is stuck in
  // when they need this page. The project only decides which environments a
  // domain can be bound into, and those come from the console's roster: the
  // control plane read by the URL's forge project, which needs no daemon and
  // no Reliant project (consoleContext.ts). The daemon's topology only ever
  // adds to it.
  const { roster, forgeProject } = useForgeConsole();
  const envs = roster.envs;
  // Over a set (hooks/appSet.tsx) each environment is every member's of that
  // name: a binding is written against ONE member's environment, so the
  // dialogs offer the chosen app's (AppPickerField) and the list names a
  // member environment by its name, as one app's does.
  const set = useAppSet();
  const defaultApp = useDefaultMember(forgeProject);
  const [addApp, setAddApp] = useState(defaultApp);
  const [rebindApp, setRebindApp] = useState(defaultApp);
  const envsState: DomainEnvsState = rosterReadFailed(roster)
    ? "failed"
    : roster.isLoading || roster.resolvingName
      ? "loading"
      : "ready";

  const { data, isLoading } = useForgeDomains();

  const [expanded, setExpanded] = useState<string | null>(null);
  const [addOpen, setAddOpen] = useState(false);
  const lock = useObsReadOnly();
  /** The domain being re-bound, or null. Reuses the add dialog's picker. */
  const [rebinding, setRebinding] = useState<ForgeDomain | null>(null);
  const [removing, setRemoving] = useState<ForgeDomain | null>(null);

  const add = useAddDomain();
  const bind = useBindDomain();
  const unbind = useUnbindDomain();
  const remove = useRemoveDomain();
  const verify = useVerifyDomain();

  const cloudRunIds = useMemo(
    () => envs.map(environmentIdOf).filter((id): id is string => !!id),
    [envs]
  );
  // A set's environment ids are never read as such: each member's is (its own targets, by its own names).
  const statuses = useCloudEnvStatuses(set ? expandEnvIds(set, cloudRunIds) : cloudRunIds);

  /**
   * The environments a domain can be bound into: the ones the control plane
   * RUNS, because a binding is written against a control-plane environment id
   * and a local env has nothing to serve.
   *
   * Their targets come from the control plane's own deployment status when it
   * has answered — it is what will route the domain, and it needs no daemon —
   * and from forge's report until then. Either way only what can serve HTTP
   * is offered (domainTargetsOf). Not memoised: the status map is rebuilt per
   * render, and the dialog does not reset on a new list.
   */
  const targetEnvs: DomainTargetEnv[] = envs.flatMap((env) => {
    const environmentId = environmentIdOf(env);
    if (!environmentId) return [];
    const status = statuses.get(environmentId);
    const targets = domainTargetsOf(status?.data?.workloads ?? hostedWorkloadsOf(env.forge));
    return [
      {
        name: env.name,
        environmentId,
        targets,
        targetsLoading: targets.length === 0 && !status?.data && !!status?.isLoading,
      },
    ];
  });

  /** Over a set: the environments `app` can bind into, each that member's own. */
  const targetEnvsOf = (app: string): DomainTargetEnv[] =>
    envs.flatMap((env) => {
      const member = memberEnv(set, app, env.name);
      const environmentId = member ? cloudRunIdOf({ cloud: member, forge: null }) : null;
      if (!environmentId) return [];
      const status = statuses.get(environmentId);
      const targets = domainTargetsOf(status?.data?.workloads ?? []);
      return [{ name: env.name, environmentId, targets, targetsLoading: targets.length === 0 && !status?.data && !!status?.isLoading }];
    });

  /** A binding stores an environment id; the reader knows a name. */
  const envNameFor = useCallback(
    (environmentId: string) =>
      set && appOfEnvId(set, environmentId)
        ? mergedEnvName(canonicalEnvId(set, environmentId))
        : (targetEnvs.find((env) => env.environmentId === environmentId)?.name ?? environmentId),
    [set, targetEnvs]
  );

  /** `domain` as the list shows it: over a set, its target named as the set names it (`app/name` on a collision). */
  const targetCollisions = set
    ? collidingNames(data?.domains ?? [], (domain) => (domain.binding ? appOfEnvId(set, domain.binding.environmentId) : undefined), (domain) => domain.binding?.target ?? "")
    : null;
  const shown = (domain: ForgeDomain): ForgeDomain => {
    const binding = domain.binding;
    if (!set || !binding?.target) return domain;
    return { ...domain, binding: { ...binding, target: qualify(set, "workloads", appOfEnvId(set, binding.environmentId), binding.target, targetCollisions ?? undefined) } };
  };

  /** The member a re-bound domain is served by; null when no member's environment holds it (the dialog asks). */
  const rebindOwner = rebinding?.binding ? (appOfEnvId(set, rebinding.binding.environmentId) ?? null) : null;

  const domains = data?.domains ?? [];
  const availability = data?.availability ?? "available";

  const onAdd = useCallback(
    async (args: {
      hostname: string;
      environmentId?: string;
      target?: string;
      redirectTo?: string;
    }) => {
      const result = await add.mutateAsync(args);
      setAddOpen(false);
      // Open the new domain straight away: its records are the next thing
      // the user needs, and making them find the row first would be a step
      // whose only content is "the thing you just created is here".
      setExpanded(result.domain.id);
    },
    [add]
  );

  const onRebind = useCallback(
    async (args: {
      hostname: string;
      environmentId?: string;
      target?: string;
      redirectTo?: string;
    }) => {
      if (!rebinding || !args.environmentId) return;
      await bind.mutateAsync({
        domainId: rebinding.id,
        environmentId: args.environmentId,
        target: args.target,
        redirectTo: args.redirectTo,
      });
      setRebinding(null);
    },
    [bind, rebinding]
  );

  if (availability !== "available") {
    return (
      <div className="p-6">
        <ConsolePageHeader title="Custom domains" subtitle="Serve your project on a hostname you own." />
        <div className="rounded-lg border border-border bg-surface p-4">
          <p className="text-sm text-ink">
            {DOMAIN_AVAILABILITY_EXPLANATIONS[availability]}
          </p>
          {availability === "unreachable" && data?.detail && (
            <p className="mt-1 text-xs text-ink-muted">{data.detail}</p>
          )}
        </div>
      </div>
    );
  }

  return (
    <div className="p-6">
      <ConsolePageHeader
        title="Custom domains"
        subtitle={
          <>
            Serve this project on a hostname you own. Adding one tells you the DNS to publish;
            Reliant verifies it, obtains a certificate and starts serving.{" "}
            <a
              href={CUSTOM_DOMAINS_DOCS_URL}
              target="_blank"
              rel="noreferrer"
              className="text-primary-ink underline underline-offset-2"
            >
              How custom domains work
            </a>
          </>
        }
        actions={[
          {
            label: "Add domain",
            onClick: () => setAddOpen(true),
            variant: "primary",
            // The demo console: no writes, said on hover of every control (obsReadOnly.tsx).
            disabled: lock.readOnly,
            icon: <Plus className="h-4 w-4" aria-hidden="true" />,
          },
        ]}
      />

      {isLoading && domains.length === 0 ? (
        <p className="text-sm text-ink-muted">Loading domains…</p>
      ) : domains.length === 0 ? (
        <ProjectEmptyCta
          testId="domains-empty"
          icon={<Globe />}
          title="No custom domains yet"
          action={
            lock.readOnly ? undefined : (
              <Button variant="primary" size="md" leftIcon={<Plus className="h-4 w-4" />} onClick={() => setAddOpen(true)}>
                Add domain
              </Button>
            )
          }
          deploy={<DeployWithAgentButton env={null} />}
          learn="domains"
        >
          <p>Your organization holds no domains. Add one to serve this project on a hostname you own instead of the generated one.</p>
        </ProjectEmptyCta>
      ) : (
        <ul className="flex flex-col gap-2" aria-label="Custom domains">
          {domains.map((original) => {
            const domain = shown(original);
            const open = expanded === domain.id;
            return (
              <DomainRow
                key={domain.id}
                domain={domain}
                open={open}
                onToggle={() => setExpanded(open ? null : domain.id)}
                binding={domain.binding && !domain.binding.redirectTo ? `${domain.binding.target} in ${envNameFor(domain.binding.environmentId)}` : bindingSummary(domain.binding)}
              >
                <DomainDetail
                  domain={domain}
                  envNameFor={envNameFor}
                  onVerify={() => verify.mutate({ domainId: domain.id })}
                  onRebind={() => setRebinding(original)}
                  onUnbind={() => unbind.mutate({ domainId: domain.id })}
                  onRemove={() => setRemoving(original)}
                  isVerifying={verify.isPending && verify.variables?.domainId === domain.id}
                  actionError={
                    [verify.error, unbind.error, bind.error].find(Boolean)?.message ?? null
                  }
                />
              </DomainRow>
            );
          })}
        </ul>
      )}

      <AddDomainDialog
        open={addOpen}
        onClose={() => setAddOpen(false)}
        envs={set ? targetEnvsOf(addApp) : targetEnvs}
        envsState={envsState}
        appField={<AppPickerField value={addApp} onChange={setAddApp} />}
        takenHostnames={domains.map((domain) => domain.hostname)}
        onSubmit={onAdd}
        isSubmitting={add.isPending}
        error={add.error}
      />

      {/* Rebinding reuses the add dialog's picker, with the hostname fixed and
          the current binding pre-selected. The same decision is being made,
          so it should look the same. */}
      {rebinding && (
        <AddDomainDialog
          open
          onClose={() => setRebinding(null)}
          envs={set ? targetEnvsOf(rebindOwner ?? rebindApp) : targetEnvs}
          envsState={envsState}
          appField={rebindOwner ? undefined : <AppPickerField value={rebindApp} onChange={setRebindApp} />}
          takenHostnames={[]}
          hostname={rebinding.hostname}
          current={rebinding.binding}
          onSubmit={onRebind}
          isSubmitting={bind.isPending}
          error={bind.error}
        />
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
            }
          );
        }}
      />
    </div>
  );
}

/**
 * One domain of the list: its hostname, state and where it points, opening
 * to `children` (its detail). `lead`: before the hostname.
 */
export function DomainRow({
  domain,
  open,
  onToggle,
  binding,
  lead,
  testId,
  children,
}: {
  domain: ForgeDomain;
  open: boolean;
  onToggle: () => void;
  /** Where it points, in words. */
  binding: string;
  lead?: ReactNode;
  testId?: string;
  children: ReactNode;
}) {
  const status = domainStatusLine(domain);
  return (
    <li
      className="overflow-hidden rounded-lg border border-border bg-surface"
      data-testid={testId ?? `domain-row-${domain.hostname}`}
    >
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3 transition hover:bg-ink/5">
        {lead}
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={open}
          className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1 text-left"
        >
          <span className="font-mono text-sm text-ink">{domain.hostname}</span>
          <DomainStateBadge state={domain.state} />
          <span
            className={cn(
              "ml-auto text-xs",
              domain.binding ? "text-ink-muted" : "text-ink-subtle"
            )}
          >
            {binding}
          </span>
          {status && (
            <span
              className={cn(
                "basis-full break-words text-xs",
                status.tone === "danger" ? "text-danger-ink" : "text-ink-muted"
              )}
              data-testid="domain-status-line"
            >
              {status.text}
            </span>
          )}
        </button>
      </div>
      {open && <div className="border-t border-border/60 px-4 py-4">{children}</div>}
    </li>
  );
}
