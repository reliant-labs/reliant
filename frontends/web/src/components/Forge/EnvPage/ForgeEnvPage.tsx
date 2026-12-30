// Copyright (c) 2025 Reliant Labs

/**
 * Route component for /forge/p/$project/environments/$env — ONE ENVIRONMENT,
 * as a configured object (Configure › Environments › <env>).
 *
 * ── THE ENVIRONMENT AS AN OBJECT, NOT A SECOND CONSOLE ──────────────────────
 *
 * The tabs are what only this page can answer (envTabs.ts):
 *
 *   Overview · Identity             the control plane only (O-14). Render
 *                                   with the daemon asleep.
 *   Running                         what `forge env up` runs on the daemon's
 *                                   machine — a LOCAL env's first question.
 *
 * Its releases, secrets, domains and activity are the project's pages scoped
 * to it, linked from under the tabs; a retired `?tab=` for one of them
 * redirects there.
 *
 * ── WHEN THIS PAGE ASKS THE DAEMON WITHOUT A TAB ASKING ─────────────────────
 *
 * Only to learn what an environment IS when the control plane cannot say:
 *
 *   - the env's status (forge's `runtime.lifecycle`), when the control plane
 *     has no row or records it as local — that is how dev is known to be a
 *     local env that runs from the working tree rather than one that was
 *     "never built";
 *   - forge's topology, when the control plane has no row — for the release
 *     forge's own ledger has bound, and the Register action.
 *
 * An environment the control plane records as deployed — persistent, preview
 * or self-managed — makes ZERO daemon calls until a daemon tab is opened
 * (ForgeEnvPage.liveNoDaemon.test.tsx).
 *
 * ── HEADER ACTIONS ──────────────────────────────────────────────────────────
 *
 * Promote and Deploy sit in the header on every tab of a deployed env, and
 * are disabled with a reason rather than hidden (EnvPageHeader).
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import type { z } from "zod";
import type { forgeConsoleEnvSearchSchema } from "@/routeSchemas";

import { cn } from "@/lib/utils";
import { adminActionsUIEnabled } from "@/lib/adminActionsFeature";
import { useForgeDomains } from "@/hooks/forge-domain-queries";
import {
  useCloudEnvStatus,
  useForgeEnvStatus,
  useForgeTopology,
  useLiveView,
} from "@/hooks/forge-queries";
import { useGoToBilling } from "@/hooks/useGoToBilling";
import { useDaemonList } from "@/hooks/useOnboardingQueries";
import { isAwakeMachine } from "@/lib/chatMachine";
import { projectCheckoutMissing } from "@/lib/daemon-errors";
import { FORGE_API_DISABLED_COPY } from "@/lib/forgeApiDisabled";
import { daemonSideForTab, daemonSideOf, type ForgeProjectName } from "@/services/forge/environments";
import { isPlacedKind } from "@/services/forge/live";
import { lifecycleOf } from "@/services/forge/roster";
import { isLocalLifecycle } from "@/services/forge/status";
import { environments } from "@/services/forge/topology";
import { useProjectStore } from "@/store/projectStore";
import { isForgeShell } from "@/lib/shell";
import { useOrgScope } from "@/lib/orgScope";
import { OrgSwitchGate } from "@/components/Orgs/OrgSwitchGate";
import { RunFromTerminal } from "@/components/ForgeShell/RunFromTerminal";

import { DeployDialog } from "../Deploy/DeployDialog";
import { useForgeConsole, type ForgeConsole } from "../Console/consoleContext";
import { PromoteDialog } from "../Promote/PromoteDialog";
import { CloudNotice } from "../SourceNotices";
import { EnvLifecycleControls } from "./EnvLifecycleControls";
import { EnvPageHeader } from "./EnvPageHeader";
import { envHeadline } from "./envHeadline";
import { IdentityTab } from "./IdentityTab";
import { ClaimedPauseBanner } from "./ClaimedPauseBanner";
import { QueuedDeployBanner } from "./QueuedDeployBanner";
import { EnvPromotions } from "./EnvPromotions";
import { EnvServices } from "./EnvServices";
import { EnvClientReleases } from "./EnvClientReleases";
import { OverviewTab, RunningTab } from "./EnvTabPanels";
import { MACHINE_FORGE_TOO_OLD_TITLE } from "../DaemonCommandFailure";
import { daemonCommandFailure } from "@/lib/daemonFailure";
import { resolveTab, retiredTabOf, RETIRED_TABS, tabNeedsDaemon, tabParam, tabsFor, type EnvTab } from "./envTabs";
import Link from "@/components/forge-ui/link";

/**
 * A link may name the org it was written for (`?org=`: the control plane's
 * queued-deploy action URL does). The page reads the control plane in the
 * ACTIVE org, so for another org it asks before switching (OrgSwitchGate) and
 * reads nothing until the person has chosen; it never switches on its own.
 */
export function ForgeEnvPage() {
  const navigate = useNavigate();
  // Not strict: the page is mounted at `/forge/p/$project/environments/$env`
  // and, in the org tree, at `/o/$org/apps/$project/environments/$env`
  // (forgeConsoleRoutes.tsx); both validate this search (forgeConsoleEnvSearchSchema).
  const { org } = useSearch({ strict: false }) as z.output<typeof forgeConsoleEnvSearchSchema>;
  const dismissOrg = () =>
    void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, org: undefined }), replace: true });
  return (
    <OrgSwitchGate requestedOrgId={org} onDismiss={dismissOrg} subject="environment link" testIdPrefix="env-org">
      <EnvPageContent />
    </OrgSwitchGate>
  );
}

function EnvPageContent() {
  const navigate = useNavigate();
  const { env: envName = "" } = useParams({ strict: false }) as { env?: string };
  const { secret: secretParam, tab: tabSearch } = useSearch({ strict: false }) as z.output<typeof forgeConsoleEnvSearchSchema>;
  // The console says which project this is (consoleContext.ts): the forge
  // project the URL names, and the Reliant project that declares it — null
  // when none here does, and then there is no daemon to ask.
  const { forgeProject, projectId, href } = useForgeConsole();
  const currentProject = useProjectStore((state) => state.currentProject);

  // ── THE BACKEND: the record of this environment. ──
  // The join key is the forge project name in the URL, so this needs no daemon.
  const projectName: ForgeProjectName = { name: forgeProject, source: "project" };
  const live = useLiveView(forgeProject);
  const liveEnv = useMemo(
    () => (live.data?.envs ?? []).find((candidate) => candidate.name === envName) ?? null,
    [live.data, envName]
  );

  // ── WHAT THIS ENVIRONMENT IS, when the backend cannot say. ──
  const backendSettled = !live.isLoading;
  const backendKnowsDeployed = !!liveEnv && liveEnv.kind !== "local" && liveEnv.kind !== "unknown";
  const askDaemonForIdentity = backendSettled && !backendKnowsDeployed;

  // The tab the reader clicked, and the URL it was clicked FROM. A click wins
  // over the URL only until the URL moves — the navigation lands a beat later
  // and then agrees with it, and a Back/Forward moves the URL somewhere else,
  // which must win. Comparing against the URL at click time, rather than
  // clearing state in an effect, is what lets Back work without a flicker.
  const [clicked, setClicked] = useState<{ tab: EnvTab; fromUrl: string | undefined } | null>(null);
  const requestedTab = clicked && clicked.fromUrl === tabSearch ? clicked.tab : null;
  const askedTab = requestedTab ?? tabSearch;
  const tabWantsDaemon = !isForgeShell() && tabNeedsDaemon(askedTab);

  // A header action is a request for the daemon too: Promote and Deploy are
  // planned by forge on the user's checkout.
  const [pendingAction, setPendingAction] = useState<"promote" | "deploy" | null>(null);
  const [actionAsked, setActionAsked] = useState(false);
  const daemonWanted = askDaemonForIdentity || tabWantsDaemon || actionAsked;

  const topology = useForgeTopology(projectId, { enabled: daemonWanted });
  // A cached answer counts (the sidebar may have asked); an unasked, uncached
  // daemon is "not asked yet", never "offline".
  const daemonAsked = daemonWanted || topology.data !== undefined || topology.error !== null;
  const daemon = daemonSideOf(topology.data, topology.error);
  const checkoutMissing = projectCheckoutMissing(topology.error);
  // The machine answered and forge failed: said as that, not as "needs your daemon".
  const daemonFailure = daemonCommandFailure(topology.error);

  // What a daemon TAB waits on. Topology is a whole forge run (~30s on a real
  // project); the registry knows a machine is up in milliseconds, so an awake
  // machine lets the tab ask its own question at once (daemonSideForTab). The
  // list is asked only while a daemon tab is open — a backend tab still makes
  // no machine read at all — and a disabled read still sees what another
  // surface fetched. The header actions keep `daemon`: Promote needs forge's
  // report, not just a machine.
  const machines = useDaemonList({ enabled: tabWantsDaemon });
  const tabDaemon = daemonSideForTab(daemon, (machines.data ?? []).some(isAwakeMachine));

  const forgeEnv = useMemo(() => {
    const report = topology.data?.kind === "report" ? topology.data.report : null;
    return report ? (environments(report).find((candidate) => candidate.env === envName) ?? null) : null;
  }, [topology.data, envName]);

  const envStatus = useForgeEnvStatus(
    askDaemonForIdentity || tabWantsDaemon ? projectId : null,
    envName
  );
  const envStatusReport = envStatus.data?.kind === "report" ? envStatus.data.report : null;
  const lifecycle = lifecycleOf(liveEnv, forgeEnv, isLocalLifecycle(envStatusReport));

  // The forge shell has no daemon (lib/shell.ts): a tab that reads the
  // checkout is not offered there, and its link lands on Overview.
  const forgeShell = isForgeShell();
  const offered = (spec: { id: EnvTab }) => !forgeShell || !tabNeedsDaemon(spec.id);
  const resolvedTab = requestedTab && tabsFor(lifecycle).some((spec) => spec.id === requestedTab)
    ? requestedTab
    : resolveTab(tabSearch, lifecycle);
  const tab: EnvTab = offered({ id: resolvedTab }) ? resolvedTab : "overview";

  // ── The backend's per-env reads. ──
  const placedId = liveEnv && isPlacedKind(liveEnv.kind) ? liveEnv.id : null;
  const cloudStatus = useCloudEnvStatus(placedId);

  // Billing, with this page as the way back (and its project in the URL), for
  // the org this page read the environment in: the link carries it, so
  // billing asks before acting in another org rather than paying for the
  // wrong one.
  const orgScope = useOrgScope();
  const goToBilling = useGoToBilling("forge", { orgId: orgScope.orgId });

  const [promoteOpen, setPromoteOpen] = useState(false);
  const [deployOpen, setDeployOpen] = useState(false);

  // The org's domains — a control-plane read, asked only while a tab that
  // shows them is open, and only for an env the platform could bind one to.
  const domainsShown = !!liveEnv && tab === "overview";
  const domains = useForgeDomains({ enabled: domainsShown });

  // A tab change is a history entry: people link each other to a tab, and
  // Back should step back through the tabs they opened.
  const selectTab = useCallback(
    (next: EnvTab) => {
      setClicked({ tab: next, fromUrl: tabSearch });
      void navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({ ...prev, tab: tabParam(next, lifecycle) }),
      });
    },
    [navigate, lifecycle, tabSearch]
  );

  const openDomainsScreen = useCallback(() => {
    void navigate({ href: href({ kind: "domains" }) });
  }, [navigate, href]);

  // A retired tab (Releases, Activity, Secrets, Domains) is the project's page
  // now, scoped to this environment: a link that still names one lands there.
  const retired = retiredTabOf(tabSearch);
  useEffect(() => {
    if (!retired) return;
    const page = RETIRED_TABS[retired];
    const extra = page === "secrets" && secretParam ? { env: envName, secret: secretParam } : { env: envName };
    void navigate({ href: href({ kind: page }, extra), replace: true });
  }, [retired, navigate, href, envName, secretParam]);

  // ── Header actions: always present on a deployed env, disabled with a reason. ──
  const latestRelease = topology.data?.kind === "report" ? (topology.data.report.latest_release ?? null) : null;
  const currentRelease = liveEnv?.release || forgeEnv?.release || "";
  // Until something has asked the daemon there is no reason to show: the
  // buttons are enabled, and a click asks (see the effect below).
  const daemonReason = !daemonAsked
    ? null
    : daemon === "ok"
      ? null
      : daemon === "loading"
        ? "Checking your daemon…"
        : daemon === "disabled"
          ? FORGE_API_DISABLED_COPY
          : daemon === "no-checkout"
            ? "Needs a checkout of this project on one of your machines: forge plans this against it."
            : daemonFailure?.kind === "machine-forge-too-old"
              ? MACHINE_FORGE_TOO_OLD_TITLE + "."
              : daemonFailure
                ? "forge failed on your machine; it plans this against your checkout."
                : "Needs your daemon: forge plans this against your checkout.";
  const promoteReason =
    daemonReason ??
    (!daemonAsked
      ? null
      : !latestRelease
        ? "No release has been cut from this checkout yet. Run forge env build --release."
        : latestRelease === currentRelease
          ? `Already on the latest release, ${latestRelease}.`
          : null);

  const requestAction = useCallback((action: "promote" | "deploy") => {
    setActionAsked(true);
    setPendingAction(action);
  }, []);

  // Open the requested dialog once the daemon has answered — or drop the
  // request, leaving the button disabled with the reason it now knows.
  useEffect(() => {
    if (!pendingAction || daemon === "loading") return;
    if (pendingAction === "promote" && promoteReason === null && latestRelease) setPromoteOpen(true);
    if (pendingAction === "deploy" && daemonReason === null) setDeployOpen(true);
    setPendingAction(null);
  }, [pendingAction, daemon, promoteReason, daemonReason, latestRelease]);

  const tabs = tabsFor(lifecycle).filter(offered);
  const headline = liveEnv && lifecycle !== "local" ? envHeadline(liveEnv, cloudStatus.data) : null;
  const identityLoading = !backendSettled || (askDaemonForIdentity && envStatus.isLoading && !envStatus.data && !liveEnv);

  return (
    <div className="space-y-8" data-testid="forge-env-page" data-tab={tab} data-lifecycle={lifecycle}>
      <EnvPageHeader
        lifecycleControls={
          liveEnv && placedId ? (
            <EnvLifecycleControls
              environmentId={liveEnv.id}
              envName={envName}
              project={forgeProject}
              status={cloudStatus.data}
              onManageDomains={openDomainsScreen}
              onDeleted={() => void navigate({ href: href({ kind: "environments" }) })}
            />
          ) : null
        }
        envName={envName}
        lifecycle={lifecycle}
        live={liveEnv}
        forgeRelease={forgeEnv?.release ?? null}
        headline={headline}
        promote={
          lifecycle === "local" || forgeShell
            ? null
            : {
                target: latestRelease && latestRelease !== currentRelease ? latestRelease : null,
                disabledReason: promoteReason,
                pending: pendingAction === "promote",
                onClick: () => requestAction("promote"),
              }
        }
        deploy={
          lifecycle === "local" || forgeShell
            ? null
            : {
                disabledReason: daemonReason,
                pending: pendingAction === "deploy",
                onClick: () => requestAction("deploy"),
              }
        }
      />

      {/* Deploy and Promote are planned by forge against a checkout: the
          forge shell, which has no daemon, says how to run them instead. */}
      {forgeShell && (
        <RunFromTerminal
          description="Deploys and promotions run from a checkout of this project."
          commands={[
            { label: `Deploy ${envName} from your working tree`, command: `forge env deploy ${envName}` },
            ...(lifecycle === "local"
              ? [{ label: `Run ${envName} locally`, command: `forge env up ${envName}` }]
              : [{ label: `Promote a release to ${envName}`, command: `forge env promote --to ${envName}` }]),
          ]}
        />
      )}

      {/* A QUEUED deploy: accepted, recorded, waiting on a person. Above the
          tabs because it is true of every one of them, and it is the one
          thing on this page that will not change until someone acts. */}
      {liveEnv && (
        <QueuedDeployBanner
          release={liveEnv.release}
          holds={liveEnv.holds}
          onSetUpBilling={goToBilling}
        />
      )}

      {/* A CLAIMED app without billing: when its servers and databases pause. */}
      {liveEnv && <ClaimedPauseBanner forgeProject={forgeProject} environmentId={liveEnv.id} onSetUpBilling={goToBilling} />}

      {/* The control plane could not answer at all — a role without deploy
          read access, a build with no control plane, an outage. Said once. */}
      <CloudNotice availability={live.data?.availability} detail={live.data?.detail} />

      {/* Scrolls sideways rather than wrapping at a narrow width: a wrapped
          tab row reads as two rows of unrelated controls. */}
      <div
        className="flex items-center gap-1 overflow-x-auto border-b border-border"
        role="tablist"
        aria-label={`${envName} views`}
        onKeyDown={(event) => {
          // Arrow keys move between tabs (WAI-ARIA tabs pattern).
          if (event.key !== "ArrowRight" && event.key !== "ArrowLeft") return;
          const index = tabs.findIndex((spec) => spec.id === tab);
          const step = event.key === "ArrowRight" ? 1 : -1;
          const next = tabs[(index + step + tabs.length) % tabs.length];
          if (!next) return;
          event.preventDefault();
          selectTab(next.id);
          document.getElementById(`env-tab-button-${next.id}`)?.focus();
        }}
      >
        {tabs.map((spec) => (
          <TabButton key={spec.id} active={tab === spec.id} id={spec.id} onSelect={selectTab}>
            {spec.label}
          </TabButton>
        ))}
      </div>

      <div role="tabpanel" id={`env-tab-${tab}`} aria-labelledby={`env-tab-button-${tab}`}>
        {identityLoading && (tab === "overview" || tab === "running") ? (
          <div className="space-y-4" data-testid="live-loading" aria-busy="true">
            <div className="h-28 animate-pulse rounded-xl bg-ink/5 motion-reduce:animate-none" />
            <div className="h-40 animate-pulse rounded-xl bg-ink/5 motion-reduce:animate-none" />
          </div>
        ) : tab === "overview" ? (
          <OverviewTab
            envName={envName}
            live={liveEnv}
            liveLoading={live.isLoading}
            forgeEnv={forgeEnv}
            daemon={daemon}
            daemonError={topology.error}
            checkoutMissing={checkoutMissing}
            projectName={currentProject?.name}
            projectId={projectId}
            forgeProject={projectName.name}
            domains={domains.data}
            domainsLoading={domains.isLoading}
            onManageDomains={openDomainsScreen}
            workloadsHref={href({ kind: "overview" }, { env: envName })}
            cloudStatus={cloudStatus.data}
            cloudStatusLoading={cloudStatus.isLoading}
            domainsHref={href({ kind: "domains" })}
            promotions={
              liveEnv && projectName.name && lifecycle !== "local" ? (
                <EnvPromotions
                  project={projectName.name}
                  env={{ id: liveEnv.id, name: envName }}
                  releaseHref={(version) => href({ kind: "release", version }, { env: envName })}
                  releasesHref={href({ kind: "releases" }, { env: envName })}
                />
              ) : undefined
            }
            services={
              liveEnv && projectName.name && lifecycle !== "local" ? (
                <EnvServices project={projectName.name} envName={envName} href={href} />
              ) : undefined
            }
            clientReleases={
              liveEnv && lifecycle !== "local" ? (
                <EnvClientReleases
                  env={{ id: liveEnv.id, name: envName }}
                  releaseHref={(version) => href({ kind: "release", version }, { env: envName })}
                />
              ) : undefined
            }
          />
        ) : tab === "identity" ? (
          <IdentityTab
            envName={envName}
            lifecycle={lifecycle}
            live={liveEnv}
            liveLoading={live.isLoading}
          />
        ) : (
          <RunningTab
            envName={envName}
            daemon={tabDaemon}
            envStatus={envStatus.data}
            envStatusLoading={envStatus.isLoading}
            envStatusError={envStatus.error as Error | null}
            onRetry={() => {
              void topology.refetch();
              void envStatus.refetch();
            }}
            retrying={envStatus.isFetching}
            projectName={currentProject?.name}
            checkoutMissing={checkoutMissing}
          />
        )}
      </div>

      <ScopedPages envName={envName} href={href} local={lifecycle === "local"} />

      {promoteOpen && latestRelease && (
        <PromoteDialog
          isOpen
          onClose={() => setPromoteOpen(false)}
          projectId={projectId}
          env={envName}
          release={latestRelease}
          projectName={currentProject?.name}
        />
      )}
      {deployOpen && (
        <DeployDialog
          isOpen
          onClose={() => setDeployOpen(false)}
          projectId={projectId}
          env={envName}
          projectName={currentProject?.name}
        />
      )}
    </div>
  );
}

function TabButton({
  active,
  id,
  onSelect,
  children,
}: {
  active: boolean;
  id: EnvTab;
  onSelect: (tab: EnvTab) => void;
  children: React.ReactNode;
}) {
  return (
    <button
      type="button"
      role="tab"
      id={`env-tab-button-${id}`}
      aria-selected={active}
      aria-controls={`env-tab-${id}`}
      data-testid={`env-tab-${id}`}
      tabIndex={active ? 0 : -1}
      onClick={() => onSelect(id)}
      className={cn(
        "-mb-px shrink-0 whitespace-nowrap rounded-sm border-b-2 px-3 pb-2.5 pt-1 text-ui transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ring",
        active
          ? "border-ink font-medium text-ink aria-selected:text-ink"
          : "border-transparent text-ink-muted hover:text-ink"
      )}
    >
      {children}
    </button>
  );
}

/**
 * The project pages this environment's other facts live on, each scoped to it.
 * They used to be tabs here (a second copy of each page per environment).
 */
function ScopedPages({
  envName,
  href,
  local,
}: {
  envName: string;
  href: ForgeConsole["href"];
  /** A local environment runs the working tree: it has secrets, and no releases, domains or deploy activity. */
  local: boolean;
}) {
  const all = [
    { kind: "releases", label: "Releases" },
    { kind: "secrets", label: "Secrets" },
    { kind: "domains", label: "Domains" },
    { kind: "activity", label: "Activity" },
    // Behind ADMIN_ACTIONS_UI until the control plane serves admin actions.
    ...(adminActionsUIEnabled() ? [{ kind: "admin-actions", label: "Admin actions" } as const] : []),
  ] as const;
  const pages = local ? all.filter((page) => page.kind === "secrets") : all;
  return (
    <nav aria-label={`More about ${envName}`} className="flex flex-wrap items-center gap-x-5 gap-y-1 border-t border-border pt-6 text-ui text-ink-muted" data-testid="env-scoped-pages">
      <span>Also for {envName}:</span>
      {pages.map((page) => (
        <Link key={page.kind} href={href({ kind: page.kind }, { env: envName })} className="no-color text-ink underline-offset-4 hover:underline" data-testid={`env-scoped-${page.kind}`}>
          {page.label}
        </Link>
      ))}
    </nav>
  );
}
