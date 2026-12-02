// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Strategies and GTM › Strategy library: one route (`/gtm/strategy`),
 * two rows in the nav. Views on the URL: the org's strategies (default, by
 * status `?tab=`), one strategy (`?strategy=<id>`), and the library
 * (`?view=library`, one entry open over it with `&entry=<key>`).
 */

import { useSearch } from "@tanstack/react-router";

import PageHeader from "@/components/forge-ui/page_header";

import { GtmShell } from "../shared/GtmShell";
import { LibraryView } from "./Library";
import { useStrategyNav, type StrategyPageView } from "./nav";
import { StrategiesView, StrategyDetail } from "./Strategies";

export function StrategyPage() {
  return (
    <GtmShell page="strategy">
      <StrategyView />
    </GtmShell>
  );
}

export function StrategyView() {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const nav = useStrategyNav();
  const view: StrategyPageView = search.view === "library" ? "library" : "strategies";
  const strategyId = typeof search.strategy === "string" ? search.strategy : "";
  const entryKey = typeof search.entry === "string" ? search.entry : "";

  if (view === "library") {
    return (
      <>
        <PageHeader title="Strategy library" meta={<span>Proven go-to-market plays to start a strategy from. Each is a starting point to tailor, not a script.</span>} className="" />
        <LibraryView onStarted={nav.strategy} entryKey={entryKey} onOpenEntry={nav.entry} onCloseEntry={nav.library} />
      </>
    );
  }
  return strategyId ? <StrategyDetail id={strategyId} /> : <StrategiesView />;
}
