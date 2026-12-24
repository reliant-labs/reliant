// Copyright (c) 2026 Reliant Labs

/**
 * Storage's lists (U6c): every environment's buckets, and the same across
 * several apps, blended (dev-docs/design/group-console.md). The bucket browser itself is StorageBrowser; these are
 * the ways into it. Storage is object storage only (U6e, owner: "data and
 * storage got mixed up"): the managed Postgres databases live on Data.
 */

import { useMemo, type ReactNode } from "react";
import { HardDrive } from "lucide-react";

import Link from "@/components/forge-ui/link";
import Tag from "@/components/forge-ui/tag";
import { learnUrl } from "@/lib/learnLinks";
import { withSearch } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { consolePath } from "../Console/paths";
import { AppTag, BlendHeader, blendTagged, useBlendScope, type BlendedApp } from "../Console/blend";
import { AddWithAgent } from "../Console/blend/AddWithAgent";
import { BlendAppLines } from "../Console/blend/AppLines";
import { ENV_ALL } from "../Console/envScope";
import type { SeveralApp } from "../Console/severalProjects";
import { GettingStarted } from "../GettingStarted";
import type { StorageBucket } from "@/services/controlPlane/storageBrowser/storageBrowserApi";
import { useBrowsableBucketLists, useBrowsableBuckets } from "./useStorageBrowser";

const TH = "h-9 px-3 text-left text-meta font-medium text-ink-muted whitespace-nowrap";
const TD = "h-11 px-3 align-middle text-ui whitespace-nowrap";

const RUNTIME_LABEL: Record<StorageBucket["runtime"], string> = { minio: "MinIO", s3: "S3", gcs: "Google Cloud Storage", hosted: "Reliant Cloud", unknown: "—" };

export function EmptyRow({ children }: { children: ReactNode }) {
  return <p className="rounded-xl border border-dashed border-border px-4 py-5 text-ui text-ink-muted">{children}</p>;
}

export function BucketsSection({ children }: { children: ReactNode }) {
  return (
    <section className="space-y-2" data-testid="storage-buckets">
      <h2 className="flex items-center gap-2 text-section text-ink">
        <HardDrive className="size-4 text-ink-muted" aria-hidden="true" />
        Buckets
      </h2>
      {children}
    </section>
  );
}

export function BucketTable({ showApp, children }: { showApp: boolean; children: ReactNode }) {
  return (
    <div className="overflow-x-auto rounded-xl border border-border bg-surface">
      <table className="w-full min-w-[40rem] border-collapse">
        <thead>
          <tr className="border-b border-border">
            {showApp && <th className={TH}>App</th>}
            <th className={TH}>Bucket</th>
            <th className={TH}>Environment</th>
            <th className={TH}>Where</th>
            <th className={TH}>Access</th>
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

/** One environment's buckets, as rows of a BucketTable. */
export function EnvBucketRows({ envId, envName, href }: { envId: string; envName: string; href: (bucket: string) => string }) {
  const listed = useBrowsableBuckets(envId);
  if (listed.isLoading) {
    return (
      <tr className="border-b border-border-subtle last:border-b-0">
        <td colSpan={4} className={TD}>
          <span className="inline-block h-3 w-40 animate-pulse rounded bg-ink/5" aria-label={`Loading ${envName}'s buckets`} />
        </td>
      </tr>
    );
  }
  const buckets = listed.data?.buckets ?? [];
  if (listed.error || buckets.length === 0) {
    return (
      <tr className="border-b border-border-subtle last:border-b-0">
        <td className={cn(TD, "text-ink-muted")} colSpan={4}>
          {listed.error ? `${envName}'s buckets could not be read.` : `${envName} declares no bucket.`}
        </td>
      </tr>
    );
  }
  return (
    <>
      {buckets.map((bucket) => (
        <BucketRow key={`${envId}/${bucket.name}`} bucket={bucket} envName={envName} href={href(bucket.name)} />
      ))}
    </>
  );
}

/** One bucket, as a row of a BucketTable; `lead`: a first cell (the app's tag, on a page across several apps). */
export function BucketRow({ bucket, envName, href, lead, testId }: { bucket: StorageBucket; envName: string; href: string; lead?: ReactNode; testId?: string }) {
  return (
    <tr className="border-b border-border-subtle last:border-b-0 hover:bg-ink/5" data-testid={testId ?? `storage-bucket-${envName}-${bucket.name}`}>
      {lead !== undefined && <td className={TD}>{lead}</td>}
      <td className={TD}>
        <Link href={href} className="no-color font-medium text-ink hover:underline">
          {bucket.name}
        </Link>
      </td>
      <td className={TD}>
        <Tag>{envName}</Tag>
      </td>
      <td className={cn(TD, "text-ink-muted")}>{RUNTIME_LABEL[bucket.runtime]}</td>
      <td className={TD}>
        {!bucket.reachable ? (
          <span className="text-warning-ink" title={bucket.unreachableReason}>
            Unreachable
          </span>
        ) : bucket.publicRead ? (
          <span className="text-ink">Public read</span>
        ) : (
          <span className="text-ink-muted">Private</span>
        )}
      </td>
    </tr>
  );
}

// ── Several apps, blended (dev-docs/design/group-console.md) ────────────────

interface TaggedBucket {
  app: BlendedApp;
  envName: string;
  bucket: StorageBucket;
}

/**
 * Storage across the shell's apps, blended: every shown app's buckets in the
 * chosen environment (strict: an app without it is named in the notes) in
 * one table, each tagged with its app, the unreachable ones first, narrowed
 * by `?only=`. One bucket listing per environment, as the one-app page reads.
 */
export function StorageAcrossProjects({ apps, mode }: { apps: readonly SeveralApp[]; mode: "many" | "all" }) {
  const scope = useBlendScope({ apps, mode });
  const pairs = useMemo(() => scope.shown.flatMap((app) => app.envs.map((env) => ({ app, env }))), [scope.shown]);
  const lists = useBrowsableBucketLists(pairs.map(({ env }) => env.id));
  const loading = scope.loading || lists.some((list) => list.isLoading);
  const failed = pairs.filter((_, i) => !!lists[i]?.error).map(({ app, env }) => `${app.name} ${env.name}`);
  const buckets: TaggedBucket[] = pairs
    .flatMap(({ app, env }, i) => (lists[i]?.data?.buckets ?? []).map((bucket) => ({ app, envName: env.name, bucket })))
    // The unreachable first: the buckets that need someone; the rest in the apps' order.
    .sort((a, b) => Number(a.bucket.reachable) - Number(b.bucket.reachable));
  const tagged = blendTagged(scope);
  const empty = !loading && buckets.length === 0;
  const failedApps = new Set(pairs.filter((_, i) => !!lists[i]?.error).map(({ app }) => app.app));
  return (
    <div className="min-w-0 space-y-6" data-testid="console-storage" data-mode="several">
      <BlendHeader title="Storage" scope={scope} meta={loading ? undefined : <span className="text-ui text-ink-muted">{`${buckets.length} ${buckets.length === 1 ? "bucket" : "buckets"} · databases are on Data`}</span>} />
      {empty ? (
        // Nothing to list: what goes here and the agent that adds it, then where each app's storage is.
        <div className="space-y-4" data-testid="storage-buckets">
          <GettingStarted
            icon={<HardDrive />}
            title={scope.shown.length === 0 ? `None of these apps is deployed${scope.env === ENV_ALL ? "" : ` in ${scope.env}`}` : `No bucket${scope.env === ENV_ALL ? "" : ` in ${scope.env}`}`}
            about={
              <>
                Each app&apos;s object storage buckets show here: where they live and who can read them. A <code className="font-mono text-ink">forge.Bucket</code> in an app&apos;s deploy
                config adds one per environment.
              </>
            }
            agent={scope.shown.length > 0 ? <AddWithAgent resource="bucket" env={scope.env === ENV_ALL ? null : scope.env} apps={scope.shown} /> : undefined}
            projectCta={false}
            docs={{ href: learnUrl("storage"), label: "How storage works" }}
            testId="storage-blended-none"
          />
          <BlendAppLines
            title="In each app"
            lines={scope.shown.map((app) => ({ app, facts: storageFacts(app, failedApps.has(app.app)) }))}
            href={(app) => consolePath(app.app, { kind: "storage" })}
            linkLabel="Storage page"
            testId="storage-blended-apps"
          />
          {failed.length > 0 && <p className="text-meta text-ink-muted">Couldn&apos;t read the buckets of {failed.join(", ")}.</p>}
        </div>
      ) : (
        <BucketsSection>
          {loading && buckets.length === 0 ? (
            <div className="h-16 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading buckets" />
          ) : (
            <BucketTable showApp={tagged}>
              {buckets.map(({ app, envName, bucket }) => (
                <BucketRow
                  key={`${app.key}/${envName}/${bucket.name}`}
                  bucket={bucket}
                  envName={envName}
                  lead={tagged ? <AppTag app={app} href={consolePath(app.app, { kind: "storage" })} /> : undefined}
                  testId={`storage-bucket-${app.app}-${envName}-${bucket.name}`}
                  href={withSearch(consolePath(app.app, { kind: "storage" }), { env: envName, bucket: bucket.name })}
                />
              ))}
            </BucketTable>
          )}
          {failed.length > 0 && <p className="text-meta text-ink-muted">Couldn&apos;t read the buckets of {failed.join(", ")}.</p>}
        </BucketsSection>
      )}
    </div>
  );
}

/** What an app with no bucket in scope has, in a few words: the environments it was read in. */
export function storageFacts(app: Pick<BlendedApp, "envs">, failed: boolean): string {
  const names = app.envs.map((env) => env.name);
  const where = names.length === 0 ? "" : names.length === 1 ? ` in ${names[0]}` : ` in ${names.slice(0, -1).join(", ")} or ${names[names.length - 1]}`;
  return failed ? `Couldn't read its buckets${where}` : `No bucket${where}`;
}
