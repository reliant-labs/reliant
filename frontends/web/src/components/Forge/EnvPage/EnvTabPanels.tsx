// Copyright (c) 2025 Reliant Labs

/**
 * The bodies of an environment page's tabs. See envTabs.ts for which
 * environment gets which, and which tabs read the daemon.
 *
 * Every panel is built from existing pieces — LiveState,
 * LiveSecretsSection, DevStackPanel, RegisterEnvPanel —
 * re-grouped by the question they
 * answer. The Overview's sections are ConsoleSection cards, the console
 * Overview's own frame, so sibling pages read as one product.
 */

import { isForgeShell } from "@/lib/shell";
import { RunFromTerminal } from "@/components/ForgeShell/RunFromTerminal";
import { useState, type ReactNode } from "react";
import { Play, RefreshCw } from "lucide-react";

import { CardHeader } from "@/components/forge-ui/card";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Button from "@/components/forge-ui/button";
import type { DomainsState } from "@/hooks/forge-domain-queries";
import type { ProjectCheckoutMissing } from "@/gen/reliant/v1/filesystem_pb";
import { projectCheckoutMissing } from "@/lib/daemon-errors";
import { isForgeAPIDisabled } from "@/lib/forgeApiDisabled";
import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";
import { frontendsOf } from "@/services/forge/frontends";
import { declaredNotBuilt, isPlacedKind, neverBuilt, type LiveEnv } from "@/services/forge/live";
import { devStackRunsHere, type DaemonSide } from "@/services/forge/environments";
import type { ForgeEnvStatusReport } from "@/services/forge/status";
import type { ForgeOutcome, ForgeTopologyEnv } from "@/services/forge/topology";

import ConsoleSection from "../Console/parts/ConsoleSection";
import { FrontendList, FrontendsEmpty, FrontendsLoading } from "../Frontends/FrontendList";
import { formatTimestamp } from "../Overview/EnvironmentList";
import { RegisterEnvPanel } from "../Preview/RegisterEnvPanel";
import { environmentAsleep } from "../runStateVocabulary";
import { DevStackPanel } from "../Status/DevStackPanel";
import { CheckoutMissing } from "./CheckoutMissing";
import { DaemonNeeded } from "./DaemonNeeded";
import { ENV_DOMAINS_ID, EnvDomains } from "./EnvDomains";
import { LiveSecretsSection } from "./LiveSecretsSection";
import { LiveState } from "./LiveState";

/**
 * A titled section of the page. No card: sections are told apart by their
 * heading and the whitespace between them, the way the Overview's are.
 */
export function Panel({
  title,
  description,
  actions,
  testId,
  children,
  flush = false,
}: {
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  testId: string;
  children: ReactNode;
  /** No body padding — for a table or list that draws its own rows. */
  flush?: boolean;
}) {
  return (
    <section className="min-w-0 space-y-3" data-testid={testId}>
      <CardHeader title={title} description={description} actions={actions} />
      <div className={flush ? "border-t border-border" : ""}>{children}</div>
    </section>
  );
}

function PanelSkeleton({ testId, rows = 3 }: { testId: string; rows?: number }) {
  return (
    <div data-testid={testId} aria-busy="true">
      <SkeletonLoader variant="list-item" count={rows} />
    </div>
  );
}

// ── Overview (deployed env) ─────────────────────────────────────────────────

export interface OverviewTabProps {
  envName: string;
  live: LiveEnv | null;
  liveLoading: boolean;
  /** forge's own ledger row for this env, when the daemon answered. */
  forgeEnv: ForgeTopologyEnv | null;
  daemon: DaemonSide;
  /** Why the daemon side failed, when it did: a machine's own failure is shown as that. */
  daemonError?: unknown;
  projectId: string | null;
  forgeProject: string | null;
  /** The org's domains; this tab shows the ones bound here. */
  domains: DomainsState | undefined;
  domainsLoading: boolean;
  /** Opens the Domains screen, where domains are added and managed. */
  onManageDomains: () => void;
  /** The Overview scoped to this environment; "Add a domain" lands there when there is no `domainsHref`. */
  workloadsHref: string;
  /** The control plane's GetStatus for this environment: where its frontends and their URLs come from. */
  cloudStatus?: CloudEnvStatus;
  cloudStatusLoading?: boolean;
  /** The Domains screen, where "Add a domain" lands. */
  domainsHref?: string;
  /** Topology's ProjectCheckoutMissing, when that is why the daemon side failed. */
  checkoutMissing?: ProjectCheckoutMissing | null;
  /** The Reliant project's name, for the checkout-missing sentence. */
  projectName?: string;
  /** The Promotions card (EnvPromotions), under State; omitted for an env with no ledger (local). */
  promotions?: ReactNode;
  /** The Services card (EnvServices), under Promotions; omitted for a local env. */
  services?: ReactNode;
  /** The Live client releases card (EnvClientReleases), under Services; omitted for a local env. */
  clientReleases?: ReactNode;
}

export function OverviewTab(props: OverviewTabProps) {
  const { live, envName } = props;
  // Sticky for this mount. A successful Register makes the control plane hold
  // the env, so `live` turns non-null and the register panel would VANISH on
  // the very render that should confirm it worked.
  const [registered, setRegistered] = useState(false);

  if (props.liveLoading && !live) return <PanelSkeleton testId="env-overview-loading" rows={4} />;

  // ── No record in Reliant. Not "never built": forge's own ledger may well
  // have this env on a release (control-plane's prod is on v1.7.15 by its
  // file ledger and has no row here). Say what Reliant lacks, show what forge
  // knows, and offer the one action that fixes it.
  if (!live) {
    return (
      <div className="space-y-6" data-testid="env-overview-unregistered">
        <ConsoleSection title="Not registered in Reliant" testId="env-register-panel" bodyClassName="space-y-3">
          <p className="text-ui text-ink-muted">
            Reliant has no record of this environment, so its releases and secrets aren&apos;t tracked here yet. Register it from your checkout — after that it shows
            here with your daemon offline.
          </p>
          {isForgeShell() ? (
            <RunFromTerminal
              title="Register it from your terminal"
              description="The first deploy from a checkout registers the environment."
              commands={[{ label: `Deploy ${envName}`, command: `forge env deploy ${envName}` }]}
            />
          ) : props.daemon === "ok" ? (
            <RegisterEnvPanel
              projectId={props.projectId}
              envName={envName}
              forgeProject={props.forgeProject}
              declaredHere={!!props.forgeEnv}
              onRegistered={() => setRegistered(true)}
            />
          ) : props.daemon === "loading" ? (
            <SkeletonLoader variant="form-field" />
          ) : props.daemon === "no-checkout" && props.checkoutMissing ? (
            <CheckoutMissing
              missing={props.checkoutMissing}
              projectName={props.projectName}
              what={`the shape forge renders for ${envName}, which registering records`}
            />
          ) : (
            <DaemonNeeded
              what={`the shape forge renders for ${envName}, which registering records`}
              forgeDisabled={props.daemon === "disabled"}
              error={props.daemonError}
            />
          )}
        </ConsoleSection>
        {props.forgeEnv && <ForgeLedgerFacts env={props.forgeEnv} />}
      </div>
    );
  }

  return (
    <div className="space-y-6" data-testid="live-section" data-kind={live.kind}>
      {registered && (
        <p data-testid="register-done" className="text-ui text-ink">
          Registered. <span className="font-medium">{envName}</span> is tracked in Reliant now — its secrets can be set
          from the Secrets tab, with your daemon offline.
        </p>
      )}
      <ConsoleSection title="State" testId="env-state">
        {declaredNotBuilt(live) ? (
          <div className="space-y-2">
            <p data-testid="live-declared-not-built" className="text-ui text-ink-muted">
              Declared, not built yet. Its secrets can be set; a build records the first release.
            </p>
            {live.provenance !== "" && (
              <p data-testid="live-provenance" className="font-mono text-meta text-ink-muted">
                {live.provenance}
              </p>
            )}
          </div>
        ) : neverBuilt(live) ? (
          <p data-testid="live-row-blank" className="text-ui text-ink-muted">
            Registered, with nothing recorded yet. <code className="font-mono text-ink">forge env build {live.name} --release</code>{" "}
            records the first release.
          </p>
        ) : (
          <div className="space-y-2">
            <LiveState env={live} asleep={environmentAsleep(props.cloudStatus?.workloads ?? [])} />
            {/* THE PROVENANCE LINE (§2.1): images from the release's source,
                config from the render's. Descriptive, not approving. */}
            {live.provenance !== "" && (
              <p data-testid="live-provenance" className="font-mono text-meta text-ink-muted">
                {live.provenance}
              </p>
            )}
          </div>
        )}
      </ConsoleSection>

      {/* What was put here, and when: the ledger as a timeline. */}
      {props.promotions}

      {/* What runs here: the Services page's table, scoped to this env. */}
      {props.services}

      {/* Which releases the browsers on this env still run. */}
      {props.clientReleases}

      {/* Frontends: the sites people open. Each is live at its generated
          address already; a custom domain only adds a second one. Omitted for
          an env the platform does not run — it has no generated addresses. A
          site's custom domains are the Domains section's, below: its row
          counts them and links down there. */}
      {isPlacedKind(live.kind) && (
        <ConsoleSection title="Frontends" testId="env-frontends" flush>
          <EnvFrontends
            env={live}
            status={props.cloudStatus}
            loading={props.cloudStatusLoading ?? false}
            domains={props.domains}
            domainsHref={props.domainsHref ?? props.workloadsHref}
          />
        </ConsoleSection>
      )}

      {/* Every custom domain bound here, once. Omitted for an env the platform
          does not run — no domain can bind there, and an always-empty
          section is noise. */}
      {isPlacedKind(live.kind) && (
        <EnvDomains
          environmentId={live.id}
          placed
          state={props.domains}
          isLoading={props.domainsLoading}
          onManage={props.onManageDomains}
        />
      )}
    </div>
  );
}

function EnvFrontends({
  env,
  status,
  loading,
  domains,
  domainsHref,
}: {
  env: LiveEnv;
  status: CloudEnvStatus | undefined;
  loading: boolean;
  domains: DomainsState | undefined;
  domainsHref: string;
}) {
  // The section is flush for the list; anything else keeps the card's padding.
  if (!status) {
    return loading ? (
      <div className="px-4 pb-1">
        <FrontendsLoading />
      </div>
    ) : (
      <p className="px-4 pb-4 text-ui text-ink-muted" data-testid="env-frontends-unavailable">
        Reliant could not read this environment&apos;s deployments just now, so its frontends are not shown. They will appear when the next read succeeds.
      </p>
    );
  }
  const frontends = frontendsOf(
    { id: env.id, name: env.name, release: env.release },
    status.workloads,
    domains?.availability === "available" ? domains.domains : null
  );
  if (frontends.length === 0) {
    return (
      <div className="px-4 pb-4">
        <FrontendsEmpty env={env.name} />
      </div>
    );
  }
  return (
    <div className="border-t border-border-subtle">
      <FrontendList frontends={frontends} domainsHref={domainsHref} domainsAt={ENV_DOMAINS_ID} />
    </div>
  );
}

/** What forge's own (file) ledger says, for an env Reliant has no record of. */
function ForgeLedgerFacts({ env }: { env: ForgeTopologyEnv }) {
  return (
    <ConsoleSection title="In forge's ledger" testId="env-forge-ledger" bodyClassName="space-y-3">
      <p className="text-ui text-ink-muted">From your checkout&apos;s forge ledger, read through your daemon. Register to track it here.</p>
      {env.release ? (
        <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-1.5 text-sm">
          <dt className="text-ink-muted">Release</dt>
          <dd className="font-mono text-ink">{env.release}</dd>
          {env.promoted_at && (
            <>
              <dt className="text-ink-muted">Promoted</dt>
              <dd className="text-ink">{formatTimestamp(env.promoted_at)}</dd>
            </>
          )}
          {env.kube_context && (
            <>
              <dt className="text-ink-muted">Cluster</dt>
              <dd className="font-mono text-ink">
                {env.kube_context}
                {env.namespace ? ` / ${env.namespace}` : ""}
              </dd>
            </>
          )}
        </dl>
      ) : (
        <p className="text-sm text-ink-muted">Never promoted in forge&apos;s ledger.</p>
      )}
    </ConsoleSection>
  );
}

// ── Secrets ─────────────────────────────────────────────────────────────────

export function SecretsTab(props: {
  projectId: string | null;
  live: LiveEnv | null;
  envName: string;
  forgeProject: string | null;
  selectedSecret: string | null;
  onSelectSecret: (name: string | null) => void;
}) {
  return (
    <div data-testid="section-secrets">
      <LiveSecretsSection
        projectId={props.projectId}
        env={props.live}
        envName={props.envName}
        forgeProject={props.forgeProject}
        selectedSecret={props.selectedSecret}
        onSelectSecret={props.onSelectSecret}
      />
    </div>
  );
}

// ── Running (local env) ─────────────────────────────────────────────────────

export function RunningTab({
  envName,
  daemon,
  envStatus,
  envStatusLoading,
  envStatusError,
  onRetry,
  retrying,
  projectName,
  checkoutMissing,
}: {
  envName: string;
  daemon: DaemonSide;
  envStatus: ForgeOutcome<ForgeEnvStatusReport> | undefined;
  envStatusLoading: boolean;
  envStatusError: Error | null;
  onRetry: () => void;
  retrying: boolean;
  projectName?: string;
  /** Topology's ProjectCheckoutMissing, when that is why the daemon side failed. */
  checkoutMissing?: ProjectCheckoutMissing | null;
}) {
  // Not on a machine that could answer: say so, with the remedy — never
  // "your daemon isn't answering", which a retry cannot fix.
  const missing = projectCheckoutMissing(envStatusError) ?? (daemon === "no-checkout" ? checkoutMissing : null);
  if (missing) {
    return (
      <CheckoutMissing
        missing={missing}
        projectName={projectName}
        what={`what forge env up is running for ${envName}`}
        onRetry={onRetry}
        retrying={retrying}
      />
    );
  }
  if (daemon === "offline" || daemon === "no-checkout" || daemon === "disabled" || (envStatusError && !envStatus)) {
    return (
      <DaemonNeeded
        what={`what forge env up is running for ${envName} on your machine`}
        detail={envStatusError?.message}
        error={envStatusError}
        onRetry={onRetry}
        retrying={retrying}
        forgeDisabled={daemon === "disabled" || isForgeAPIDisabled(envStatusError)}
      />
    );
  }
  if ((envStatusLoading && !envStatus) || daemon === "loading") {
    return <PanelSkeleton testId="running-loading" rows={4} />;
  }

  const report = envStatus?.kind === "report" ? envStatus.report : null;
  // forge answered, and nothing it launched is up: not running, which is a
  // normal state with a one-command remedy — not an error.
  if (report && !devStackRunsHere(report)) {
    return (
      <div
        data-testid="running-stopped"
        className="flex items-start gap-3 rounded-lg border border-dashed border-border bg-surface-sunken px-4 py-4"
      >
        <Play className="mt-0.5 h-4 w-4 shrink-0 text-ink-muted" aria-hidden="true" />
        <div className="space-y-1">
          <p className="text-sm text-ink">
            <span className="font-mono">{envName}</span> isn&apos;t running on this machine.
          </p>
          <p className="text-xs text-ink-muted">
            Start it with <code className="font-mono text-ink">forge env up {envName}</code>.
          </p>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-2" data-testid="running-tab">
      <div className="flex justify-end">
        <Button
          variant="ghost"
          size="sm"
          onClick={onRetry}
          loading={retrying}
          disabled={retrying}
          leftIcon={<RefreshCw className="h-3 w-3" />}
          data-testid="running-refresh"
        >
          Re-check
        </Button>
      </div>
      <DevStackPanel
        outcome={envStatus}
        isLoading={envStatusLoading}
        error={envStatusError}
        env={envName}
        projectName={projectName}
        servicesFirst
      />
    </div>
  );
}
