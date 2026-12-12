// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Signals: threads where someone asks for what the org sells, found by
 * the Signal watch workflow (or pasted by a person), and the monitors that
 * decide what it searches. Two tabs: the Inbox (decide each signal: reply by
 * hand, dismiss, or plan a post from it) and Monitors (what to search;
 * only a person turns one on).
 *
 * Nothing here posts. Replying is a person's act on the thread itself; the
 * page only records where the reply went (UpdateSignal REPLIED).
 */

import { useState } from "react";

import PageHeader from "@/components/forge-ui/page_header";
import Tabs from "@/components/forge-ui/tabs";

import { GtmShell } from "../shared/GtmShell";
import { InboxTab } from "./InboxTab";
import { MonitorsTab } from "./MonitorsTab";

export function SignalsPage() {
  return (
    <GtmShell page="signals">
      <SignalsView />
    </GtmShell>
  );
}

type SignalsTab = "inbox" | "monitors";

export function SignalsView({
  initialTab = "inbox",
}: {
  initialTab?: SignalsTab;
}) {
  const [tab, setTab] = useState<SignalsTab>(initialTab);
  return (
    <>
      <PageHeader
        title="Signals"
        meta={
          <span>
            Threads where people ask for what you offer, and what to search for
            them.
          </span>
        }
        className=""
      />
      <Tabs
        ariaLabel="Signals"
        tabs={[
          { id: "inbox", label: "Inbox" },
          { id: "monitors", label: "Monitors" },
        ]}
        activeTab={tab}
        onChange={(id) => setTab(id as SignalsTab)}
      >
        {(active) => (
          <div className="pt-4">
            {active === "monitors" ? (
              <MonitorsTab />
            ) : (
              <InboxTab onSetUpMonitor={() => setTab("monitors")} />
            )}
          </div>
        )}
      </Tabs>
    </>
  );
}
