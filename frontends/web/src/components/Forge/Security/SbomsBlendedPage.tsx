// Copyright (c) 2026 Reliant Labs

/**
 * Security › SBOMs across several apps, BLENDED
 * (dev-docs/design/group-console.md): ONE artifacts list of every shown app's
 * releases in the page's environment, each row tagged with its app and its
 * release, the one-app page's columns after them (SbomsPage.tsx
 * artifactColumns). An artifact with no SBOM is listed, as "not scanned":
 * what is missing is the point of the page, so the rows whose scan falls
 * short come first.
 *
 * No backend read returns several apps' SBOMs: each app's summary and its
 * releases' SBOMs are read by its own probe (useFanOut), only for the shown
 * apps.
 */

import { createContext, useContext, useMemo } from "react";

import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import Link from "@/components/forge-ui/link";
import Tag from "@/components/forge-ui/tag";
import { useReleaseSboms, useVulnerabilitySummary } from "@/hooks/vulnerability-queries";
import type { ArtifactSbom, EnvVulnSummary, ScanState } from "@/services/controlPlane/vulnerabilities/types";

import { AppTag, BlendHeader, blendTagged, mergeTagged, useBlendScope, useFanOut, type BlendedPageProps } from "../Console/blend";
import { ENV_ALL } from "../Console/envScope";
import { consolePath } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { ObsLoadingRows } from "../Observability/ObsStates";
import { artifactColumns } from "./SbomsPage";
import { environmentIdOf } from "./securityBlend";
import { VulnError, VulnNotScannedYet } from "./VulnStates";
import { deployedEnvs } from "./vulnModel";

/** One artifact of one release an app runs. */
export type SbomRow = {
  a: ArtifactSbom;
  release: string;
  envNames: readonly string[];
};

export interface AppSboms {
  loading: boolean;
  error: unknown;
  /** The app's environments in scope (the summary), for "not scanned yet". */
  envs: readonly EnvVulnSummary[];
  rows: readonly SbomRow[];
  /** Releases whose SBOM read failed. */
  failedReleases: readonly string[];
  retry: () => unknown;
}

const NO_ROWS: readonly SbomRow[] = [];
const NO_ENVS: readonly EnvVulnSummary[] = [];

/** The page's environment, for every app's probe. */
const SbomsEnv = createContext<string>(ENV_ALL);

/** A probe's read: the app's summary, then each of its releases' SBOMs (memoised for useFanOut). */
function useAppSboms(app: SeveralApp): AppSboms {
  const environmentId = environmentIdOf(app, useContext(SbomsEnv));
  const summary = useVulnerabilitySummary(app.app, environmentId);
  const releases = useMemo(() => {
    const byVersion = new Map<string, { version: string; environmentId?: string; envNames: string[] }>();
    for (const env of deployedEnvs(summary.data?.environments ?? [])) {
      const entry = byVersion.get(env.releaseVersion) ?? { version: env.releaseVersion, environmentId: env.environmentId, envNames: [] };
      entry.envNames.push(env.environmentName);
      byVersion.set(env.releaseVersion, entry);
    }
    return [...byVersion.values()];
  }, [summary.data]);
  const reads = useReleaseSboms(app.app, releases);
  // The reads array is new on every render: its answers decide.
  const answers = reads.map((read) => read.data);
  const stamp = reads.map((read) => `${read.dataUpdatedAt}:${read.isLoading}:${!!read.error}`).join("|");
  const rows = useMemo(
    () => (answers.some(Boolean) ? releases.flatMap((rel, index) => (answers[index]?.artifacts ?? []).map((a) => ({ a, release: rel.version, envNames: rel.envNames }))) : NO_ROWS),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `stamp` stands for the reads' answers
    [releases, stamp]
  );
  const failedReleases = useMemo(
    () => releases.filter((_, index) => !!reads[index]?.error && !reads[index]?.data).map((rel) => rel.version),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `stamp` stands for the reads' answers
    [releases, stamp]
  );
  const loading = summary.isLoading || reads.some((read) => read.isLoading);
  const error = summary.error && !summary.data ? summary.error : null;
  const { refetch } = summary;
  return useMemo(
    () => ({ loading, error, envs: summary.data?.environments ?? NO_ENVS, rows, failedReleases, retry: refetch }),
    [loading, error, summary.data, rows, failedReleases, refetch]
  );
}

/** The rows whose scan falls short first: an artifact with no SBOM is the point of the page. */
const STATE_RANK: Record<ScanState, number> = { failed: 0, "no-sbom": 1, stale: 2, pending: 3, none: 4, scanned: 5 };
const byState = (x: SbomRow, y: SbomRow) => STATE_RANK[x.a.scanState] - STATE_RANK[y.a.scanState];

type Row = SbomRow & { app: SeveralApp };

export function SbomsBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  const tagged = blendTagged(scope);
  const fan = useFanOut(scope.shown, useAppSboms, { page: props.page });
  const merged = useMemo(() => mergeTagged(scope.shown, fan.results, (result) => result.rows, byState), [scope.shown, fan.results]);
  const rows = useMemo<Row[]>(() => merged.map(({ app, item }) => ({ ...item, app })), [merged]);
  const entries = scope.shown.flatMap((app) => {
    const result = fan.results.get(app.app);
    return result ? [{ app, result }] : [];
  });
  const notScanned = entries.filter(({ result }) => !result.loading && !result.error && result.rows.length === 0 && result.failedReleases.length === 0);
  const loading = fan.pending > 0 || entries.some(({ result }) => result.loading);

  const columns: DataTableColumn<Row>[] = [
    ...(tagged ? [{ key: "app", header: "App", render: (_: unknown, row: Row) => <AppTag app={row.app} href={consolePath(row.app.app, props.page)} /> } satisfies DataTableColumn<Row>] : []),
    {
      key: "release",
      header: "Release",
      render: (_, row) => (
        <span className="flex flex-col items-start gap-1">
          <Link href={consolePath(row.app.app, { kind: "release", version: row.release })} className="relative z-10 font-mono text-ink underline-offset-2 hover:underline">
            {row.release}
          </Link>
          {row.envNames.length > 0 && (
            <span className="flex flex-wrap gap-1">
              {row.envNames.map((name) => (
                <Tag key={name}>{name}</Tag>
              ))}
            </span>
          )}
        </span>
      ),
    },
    ...artifactColumns<Row>(Date.now()),
  ];

  return (
    <div className="min-w-0 space-y-4" data-testid="sboms-blended">
      <BlendHeader title="SBOMs" scope={scope} />
      <SbomsEnv.Provider value={scope.env}>{fan.probes}</SbomsEnv.Provider>
      {entries.map(({ app, result }) =>
        result.error ? (
          <div key={app.app} className="space-y-1.5">
            {tagged && <AppTag app={app} />}
            <VulnError error={result.error} subject={`${app.name}'s SBOMs`} onRetry={() => void result.retry()} testId={`sboms-error-${app.app}`} />
          </div>
        ) : result.failedReleases.length > 0 ? (
          <p key={app.app} className="text-meta text-ink-muted" data-testid={`sboms-release-error-${app.app}`}>
            {app.name}: the SBOMs of {result.failedReleases.join(", ")} could not be read.
          </p>
        ) : null
      )}
      {notScanned.length > 0 && notScanned.length < scope.shown.length && (
        <p className="text-meta text-ink-muted" data-testid="sboms-not-scanned-apps">
          No release with an SBOM yet: {notScanned.map(({ app }) => app.name).join(", ")}.
        </p>
      )}
      {scope.shown.length === 0 ? null : rows.length === 0 ? (
        loading ? (
          <Card padding="none">
            <ObsLoadingRows testId="sboms-loading" />
          </Card>
        ) : (
          <VulnNotScannedYet envs={entries.flatMap(({ result }) => result.envs)} />
        )
      ) : (
        <Card padding="none" className="overflow-hidden">
          <DataTable
            flush
            stacked
            ariaLabel="Artifacts and their SBOMs across apps"
            columns={columns}
            data={rows}
            getRowKey={(row) => `${row.app.app}|${row.release}|${row.a.artifactName}`}
            getRowProps={(row) => ({ className: "align-top", "data-testid": `sbom-${row.app.app}-${row.a.artifactName}`, "data-state": row.a.scanState })}
          />
        </Card>
      )}
    </div>
  );
}
