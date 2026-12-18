// Copyright (c) 2025 Reliant Labs

/**
 * THE CUSTOM DOMAINS THAT POINT AT THIS ENVIRONMENT — read-only.
 *
 * A domain is an org resource and is MANAGED on /forge/domains (see
 * ForgeDomainsPage for why it is not filed under an environment). What an
 * environment page can honestly answer is the reverse question — "what
 * hostnames serve this env right now?" — which is the list of domains whose
 * binding names this environment's id. Adding, re-binding and removing stay
 * on the Domains screen; this links there rather than growing a second copy
 * of those controls.
 *
 * Bindings are written against an environment the platform RUNS, so an
 * environment on the customer's own cluster has none, and says so.
 */

import { ExternalLink, Globe } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Status, { type StatusTone } from "@/components/forge-ui/status";
import type { DomainsState } from "@/hooks/forge-domain-queries";
import { DOMAIN_AVAILABILITY_EXPLANATIONS, DOMAIN_STATE_LABELS, type DomainState, type ForgeDomain } from "@/services/forge/domains";

import ConsoleSection from "../Console/parts/ConsoleSection";

/** The section's element id: a frontend's row links down to it. */
export const ENV_DOMAINS_ID = "env-domains";

/** The domains bound to `environmentId`, in a stable order. */
export function domainsForEnvironment(domains: ForgeDomain[], environmentId: string): ForgeDomain[] {
  return domains
    .filter((domain) => domain.binding?.environmentId === environmentId)
    .sort((a, b) => a.hostname.localeCompare(b.hostname));
}

/**
 * A domain's state as a dot and a word (the console's status contract), with
 * the vocabulary DomainStateBadge keeps on the Domains screen: the states the
 * platform is working through spin, waiting on DNS is quiet, and only a
 * failure or a conflict is coloured as a problem.
 */
const DOMAIN_STATUS: Record<DomainState, { tone: StatusTone; busy?: boolean }> = {
  "pending-dns": { tone: "neutral" },
  verifying: { tone: "neutral", busy: true },
  issuing: { tone: "neutral", busy: true },
  live: { tone: "success" },
  failed: { tone: "danger" },
  conflict: { tone: "danger" },
  unknown: { tone: "neutral" },
};

export function DomainStatus({ state }: { state: DomainState }) {
  const { tone, busy } = DOMAIN_STATUS[state];
  return (
    <span className="inline-flex shrink-0 items-center text-ui" data-testid={`domain-state-${state}`}>
      <Status tone={tone} busy={busy} label={DOMAIN_STATE_LABELS[state]} />
    </span>
  );
}

/**
 * The environment Overview's one Domains section: every custom domain bound
 * here, one line each (the hostname, what it serves, its state). The
 * Frontends section counts a site's domains and links down to this list.
 */
export function EnvDomains({
  environmentId,
  placed,
  state,
  isLoading,
  limit,
  onManage,
}: {
  environmentId: string;
  /** Whether the platform runs this environment — the only kind a domain can bind to. */
  placed: boolean;
  state: DomainsState | undefined;
  isLoading: boolean;
  /** Show at most this many; the rest are counted. */
  limit?: number;
  onManage: () => void;
}) {
  const bound = state?.availability === "available" ? domainsForEnvironment(state.domains, environmentId) : [];
  const listed = placed && !(isLoading && !state) && state?.availability === "available" && bound.length > 0;
  return (
    <ConsoleSection
      id={ENV_DOMAINS_ID}
      title="Domains"
      meta={listed ? bound.length : undefined}
      actions={
        listed ? (
          <Button variant="ghost" size="sm" onClick={onManage} data-testid="env-domains-manage">
            Manage domains
          </Button>
        ) : undefined
      }
      flush={listed}
      testId="env-overview-domains"
      className="scroll-mt-4"
    >
      <EnvDomainsBody placed={placed} state={state} isLoading={isLoading} bound={bound} limit={limit} onManage={onManage} />
    </ConsoleSection>
  );
}

function EnvDomainsBody({
  placed,
  state,
  isLoading,
  bound,
  limit,
  onManage,
}: {
  placed: boolean;
  state: DomainsState | undefined;
  isLoading: boolean;
  bound: ForgeDomain[];
  limit?: number;
  onManage: () => void;
}) {
  if (!placed) {
    return (
      <p data-testid="env-domains-not-placed" className="text-ui text-ink-muted">
        Custom domains are served for environments Reliant runs. This one runs on your own cluster, so its
        hostnames are yours to route.
      </p>
    );
  }
  if (isLoading && !state) {
    return (
      <p data-testid="env-domains-loading" className="text-ui text-ink-muted">
        Loading domains…
      </p>
    );
  }
  if (state && state.availability !== "available") {
    return (
      <p data-testid="env-domains-unavailable" className="text-ui text-ink-muted">
        {DOMAIN_AVAILABILITY_EXPLANATIONS[state.availability]}
      </p>
    );
  }
  if (bound.length === 0) {
    return (
      <div data-testid="env-domains-empty" className="flex flex-wrap items-center justify-between gap-3">
        <p className="text-ui text-ink-muted">No custom domain points here — it serves on its generated URLs.</p>
        <Button variant="outline" size="sm" onClick={onManage} leftIcon={<Globe className="h-3.5 w-3.5" />}>
          Add a domain
        </Button>
      </div>
    );
  }

  const shown = limit !== undefined ? bound.slice(0, limit) : bound;
  const hidden = bound.length - shown.length;
  return (
    <div data-testid="env-domains">
      <ul aria-label="Domains">
        {shown.map((domain) => (
          <li
            key={domain.id}
            data-testid={`env-domain-${domain.hostname}`}
            className="grid h-[var(--table-row-h)] grid-cols-[minmax(0,1fr)_minmax(0,1fr)_11rem] items-center gap-x-4 border-t border-border-subtle px-3"
          >
            {domain.state === "live" ? (
              <a
                href={`https://${domain.hostname}`}
                target="_blank"
                rel="noreferrer"
                title={domain.hostname}
                className="no-color inline-flex min-w-0 items-center gap-1 text-ui font-medium text-ink underline-offset-4 hover:underline"
              >
                <span className="truncate">{domain.hostname}</span>
                <ExternalLink className="h-3 w-3 shrink-0 text-ink-muted" aria-hidden="true" />
              </a>
            ) : (
              <span className="truncate text-ui font-medium text-ink" title={domain.hostname}>
                {domain.hostname}
              </span>
            )}
            <span className="min-w-0 truncate text-ui text-ink-muted">
              {domain.binding?.redirectTo ? `Redirects to ${domain.binding.redirectTo}` : `Serves ${domain.binding?.target || "—"}`}
            </span>
            <DomainStatus state={domain.state} />
          </li>
        ))}
      </ul>
      {hidden > 0 && (
        <p className="border-t border-border-subtle px-3 py-2.5 text-meta text-ink-muted">and {hidden} more on the Domains screen</p>
      )}
    </div>
  );
}
