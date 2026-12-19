// Copyright (c) 2025 Reliant Labs

/** The console's Activity page: a chunk of its own (forgeConsolePages.ts), in the frame of consolePageFrame.tsx. */

import { useMemo } from "react";

import { useActivity, useObservabilityOrg } from "@/hooks/observability-queries";

import { ActivityFeed } from "../Activity/ActivityFeed";
import {
  ActivityDroppedNote,
  ActivityFilterBar,
  ActivityQueryError,
  activitySearchView,
  pickerFacets,
  useActivitySearch,
  useFeedFacets,
  useLoadedFacets,
} from "../Activity/ActivityFilterBar";
import { ACTIVITY_ABOUT } from "../Activity/activityText";
import { CloudNotice } from "../SourceNotices";
import { useForgeConsole } from "./consoleContext";
import { Header, NothingDeployed, Page, RosterLoading, ScopedEnvNote, useDeployedInScope } from "./consolePageFrame";
import { DeployStatusUnread, deployStatusUnread } from "./DeployStatusUnread";
import { ENV_ALL } from "./envScope";

/**
 * The AUDIT LOG: the typed activity stream for the project — who changed what,
 * through what — searched and filtered by the URL's text, actor, actions,
 * object types, channel and time (Activity/activityUrl-model.ts), all of it
 * read server-side; the pickers' values and counts are ListActivityFacets'.
 * Promotions are not repeated here as their own timelines: a release's
 * promotions, rollbacks and deploys are the Releases page's.
 */
export function ActivityPage() {
  const { roster, forgeProject, env } = useForgeConsole();
  const { envs, scoped } = useDeployedInScope();
  const org = useObservabilityOrg();
  // A scoped environment with no live record has no id to ask for: its feed is the org-wide one, not everything.
  const scopedId = scoped?.live?.id;
  const feedScope = useMemo(
    () => (org.orgId && (env === ENV_ALL || scopedId) ? { orgId: org.orgId, projectId: forgeProject, envIds: scopedId ? [scopedId] : [] } : null),
    [org.orgId, forgeProject, env, scopedId]
  );
  const { search, onSearch, onFilter } = useActivitySearch();
  const served = useFeedFacets(feedScope, search);
  const { applied, dropped, queryError, filters, filtered } = activitySearchView(search, served.support);
  // The same read as the feed's (one request): without the server's facets, the pickers offer what it has shown.
  const feed = useActivity(feedScope, filters, { enabled: !queryError });
  const events = useMemo(() => feed.data?.pages.flatMap((page) => page.events), [feed.data]);
  const loaded = useLoadedFacets(events, `${org.orgId}|${forgeProject}`);
  const facets = pickerFacets([served], loaded);
  return (
    <Page testId="console-activity">
      <Header title="Activity" subtitle={ACTIVITY_ABOUT} />
      {roster.isLoading || roster.resolvingName ? (
        <RosterLoading />
      ) : (
        <>
          <CloudNotice availability={roster.live.data?.availability} detail={roster.live.data?.detail} />
          <ScopedEnvNote scoped={scoped} what="activity" />
          {feedScope && (
            <>
              <ActivityFilterBar search={applied} onSearch={onSearch} facets={facets} support={served.support} />
              <ActivityDroppedNote dropped={dropped} testId="activity-dropped" />
              <section className="min-w-0 border-t border-border" data-testid="activity-stream">
                {queryError ? (
                  <ActivityQueryError message={queryError} testId="activity-query-error" />
                ) : (
                  <ActivityFeed
                    scope={feedScope}
                    filters={filters}
                    onFilter={onFilter}
                    subject={forgeProject}
                    empty={filtered ? "No events match these filters." : "Nothing recorded yet."}
                    testId="activity-stream-feed"
                  />
                )}
              </section>
            </>
          )}
          {envs.length === 0 && !scoped && deployStatusUnread(roster.live) && (
            <DeployStatusUnread state={deployStatusUnread(roster.live)!} testId="activity-unread" />
          )}
          {envs.length === 0 && !scoped && !deployStatusUnread(roster.live) && (
            <NothingDeployed
              what="activity"
              about="Activity is everything that changed in this project: each promotion and rollback, what the platform observed after it, and what people and agents did."
            />
          )}
        </>
      )}
    </Page>
  );
}
