// Copyright (c) 2026 Reliant Labs

/**
 * Releases across several projects: the console's aggregate page for
 * `releases` (Console/aggregate/registry.ts). ONE timeline the server merges
 * and pages, newest first across every project in scope
 * (hooks/release-queries.ts useReleasesAcross; control-plane#4015), each row
 * naming its project and opening that release in its project alone
 * (MergedList). A release cut before releases carried a project belongs to
 * none: it is listed once, as "(no project)", and opens nothing, since no one
 * project's page holds it.
 *
 * The one-project page lays each release against that project's
 * environments (the pipeline of what is live where, a column per long-lived
 * environment, checks, previews) and promotes from there. Environments are a
 * project's own, so a timeline across projects has no such columns: the
 * subtitle says one project's page shows them.
 */

import { useMemo } from "react";
import { Tag as TagIcon } from "lucide-react";

import { useReleasesAcross } from "@/hooks/release-queries";
import type { ReleaseRecord } from "@/services/forge/releases";

import { AggregatePage } from "../Console/aggregate/AggregatePage";
import { ListNote, LoadMore, MergedList, MergedLoading, MergedReadFailed, type MergedColumn } from "../Console/aggregate/MergedList";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import { StateFrame } from "../Observability/ObsStates";
import { shortSha } from "../Tests/testsModel";
import { shortVersion } from "./releaseModel";
import { Ago } from "./releaseParts";

const COLUMNS: readonly MergedColumn<ReleaseRecord>[] = [
  {
    header: "Release",
    track: "minmax(0,2.4fr)",
    cell: (release) => (
      <span className="block min-w-0">
        <span className="block truncate font-mono text-code" title={release.gitTag && release.gitTag !== release.version ? `${release.version} · ${release.gitTag}` : release.version}>
          {shortVersion(release.version)}
          {release.gitTag && release.gitTag !== release.version ? ` · ${release.gitTag}` : ""}
        </span>
        <span className="block truncate text-meta leading-[18px] text-ink-muted" title={release.subject || undefined}>
          {release.subject || "No commit subject recorded"}
        </span>
      </span>
    ),
  },
  {
    header: "Commit",
    cell: (release) => (
      <span className="block min-w-0">
        <code className="block font-mono text-code" title={release.gitCommit || undefined}>
          {shortSha(release.gitCommit) || <span className="text-ink-muted">—</span>}
        </code>
        <span className="block truncate text-meta leading-[18px] text-ink-muted" title={release.branch}>
          {release.branch || "no branch"}
        </span>
      </span>
    ),
  },
  { header: "Author", cell: (release) => <span className="block truncate">{release.author || <span className="text-ink-muted">—</span>}</span> },
  { header: "Cut", align: "end", track: "minmax(0,0.8fr)", cell: (release) => <Ago at={release.createdAt} className="text-ink-muted" /> },
];

/** The aggregate Releases: every project's releases as one newest-first timeline, paged by the server's cursor. */
export function ReleasesAggregatePage({ apps, mode }: AggregatePageProps) {
  const timeline = useReleasesAcross(mode === "all" ? "all" : apps.map((app) => app.app));
  const rows = useMemo(() => timeline.data?.pages.flatMap((p) => p.releases) ?? [], [timeline.data]);
  return (
    <AggregatePage
      title="Releases"
      mode={mode}
      count={apps.length}
      coverage="newest first across them"
      more="One project's page shows where each release is live across its environments, and promotes one."
      testId="releases-aggregate"
    >
      {timeline.tooMany ? (
        <ListNote testId="aggregate-too-many">One timeline covers at most 50 projects. Choose 50 or fewer to see their releases together.</ListNote>
      ) : timeline.error && !timeline.data ? (
        <MergedReadFailed error={timeline.error} subject="these projects' releases" onRetry={() => void timeline.refetch()} retrying={timeline.isFetching} testId="releases-aggregate-failed" />
      ) : !timeline.data ? (
        <MergedLoading />
      ) : rows.length === 0 && (timeline.hasNextPage || timeline.isFetchNextPageError) ? (
        <>
          <ListNote testId="releases-aggregate-searching">No selected-project releases in the pages checked so far. Continue to check older releases.</ListNote>
          <LoadMore hasMore={!!timeline.hasNextPage} loading={timeline.isFetchingNextPage} failed={timeline.isFetchNextPageError} onLoad={() => void timeline.fetchNextPage()} noun="releases" testId="releases-aggregate-more" />
        </>
      ) : rows.length === 0 && timeline.data.pages.some((p) => p.incomplete) ? (
        <ListNote testId="releases-aggregate-incomplete">The server returned no continuation cursor. Older selected-project releases may be missing; update the server to load the complete timeline.</ListNote>
      ) : rows.length === 0 ? (
        <StateFrame testId="releases-aggregate-empty" icon={<TagIcon className="h-4 w-4" />} title="No releases cut yet">
          <p>None of these projects has cut a release. Select one project to see how to cut its first.</p>
        </StateFrame>
      ) : (
        <MergedList
          rows={rows}
          rowKey={(release) => release.id || `${release.project}/${release.version}`}
          projectOf={(release) => release.project}
          pageOf={(release) => ({ kind: "release", version: release.version })}
          apps={apps}
          columns={COLUMNS}
          label="Releases across projects"
          rowLabel={(release) => `${release.project}: release ${shortVersion(release.version)}${release.subject ? `, ${release.subject}` : ""}`}
          rowTestId={(release) => `releases-aggregate-row-${release.id || release.version}`}
          testId="releases-aggregate-list"
          footer={
            timeline.data.pages.some((p) => p.incomplete) ? (
              <ListNote testId="releases-aggregate-incomplete">The server returned no continuation cursor. Older selected-project releases may be missing; update the server to load the complete timeline.</ListNote>
            ) : (
              <LoadMore
                hasMore={!!timeline.hasNextPage}
                loading={timeline.isFetchingNextPage}
                failed={timeline.isFetchNextPageError}
                onLoad={() => void timeline.fetchNextPage()}
                noun="releases"
                testId="releases-aggregate-more"
              />
            )
          }
        />
      )}
    </AggregatePage>
  );
}
