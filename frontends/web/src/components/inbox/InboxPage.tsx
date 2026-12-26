// Copyright (c) 2025 Reliant Labs

/**
 * /inbox — everything waiting on the user (WORKFLOW_UI.md §8), in the current
 * project by default, with every project one click away. Interactive chats
 * awaiting an answer are here too (§14.1 decision 2): the sidebar says
 * *where*, the Inbox says *everything*.
 *
 * Items are SECTIONED BY KIND, in the server's priority order (blocking kinds
 * first). The section heading says once what each row in it asks for —
 * "Questions · 3" — so a row is just the run's name, a detail, and its action.
 * An earlier layout put the verb on every row ("Answer a question in …"),
 * which repeated the same words down the page and spent three lines a row.
 *
 * Every row can be dismissed, and so can a whole section. The rows leave at
 * once and a toast offers Undo, which restores them on the server.
 *
 * The Inbox lists what needs the person. By default the server keeps out
 * machine housekeeping (it is on each sandbox's page) and the failures of an
 * automation that keeps failing (it is on the Automations page); a quiet
 * line under the list says how many, and where they are. The two filters
 * are in Settings → Notifications.
 *
 * The same view is the phone's Inbox (`/m/inbox`, Mobile/MobileInboxScreen):
 * `titled={false}` drops the page title the mobile screen header already
 * shows, and the controls grow to touch size on a coarse pointer.
 */

import { useMemo } from "react";
import { Link } from "@tanstack/react-router";

import { InboxCategory, InboxItemKind, type InboxItem as InboxItemData } from "@/gen/reliant/v1/inbox_pb";
import { useInbox, useInboxProjectId, useInboxScope, useInboxScopeStore, type InboxScope } from "@/hooks/inbox-queries";
import { cn } from "@/lib/utils";
import { useSurface } from "@/lib/surfaceContext";
import { shellScopeNow } from "@/lib/urlState/shellScopeStore";
import { navigateWithShellScope } from "../Layout/shellScopeNav";
import { useShellCurrentProject } from "../Layout/sidebar/useShellCurrentProject";
import Card from "../forge-ui/card";
import PageHeader from "../forge-ui/page_header";
import SkeletonLoader from "../forge-ui/skeleton_loader";
import Button from "@/components/forge-ui/button";
import { AreaShell } from "../Layout/AreaShell";
import { InboxApprovalBatch, InboxItem, isTaskItem, subjectName } from "./InboxItem";
import { useDismissWithUndo } from "./useDismissWithUndo";
import { automationsPath, inboxPath, mobileMachinesPath, sandboxesPath } from "@/lib/paths";
import { ProjectEmptyCtaRow } from "@/components/EmptyState/ProjectEmptyCta";

export function InboxPage() {
  return (
    <AreaShell areaPath={inboxPath()} areaLabel="Inbox" areaNoun="inbox" learn="agents/chats">
      <InboxView />
    </AreaShell>
  );
}

/** One kind's items, under one heading. */
export interface InboxSection {
  kind: InboxItemKind;
  /** The heading: what every row in the section asks for. */
  title: string;
  items: InboxItemData[];
}

const SECTION_TITLE: Record<InboxItemKind, string> = {
  [InboxItemKind.UNSPECIFIED]: "Other",
  [InboxItemKind.APPROVAL]: "Approvals",
  [InboxItemKind.CONNECTION_GRANT_REQUEST]: "Connection access requests",
  [InboxItemKind.SECRET_REQUEST]: "Secret requests",
  [InboxItemKind.QUESTION]: "Questions",
  [InboxItemKind.WAITING_FOR_MACHINE]: "Waiting for a machine",
  [InboxItemKind.AUTOMATION_FAILING]: "Failing or broken automations",
  [InboxItemKind.AUTOMATION_LAUNCH_FAILED]: "Automations that could not start",
  [InboxItemKind.RUN_FINISHED]: "Finished runs",
  [InboxItemKind.STORAGE]: "Storage",
  [InboxItemKind.MACHINE_ALERT]: "Machine problems",
  [InboxItemKind.RECOVERY]: "Saved workspace recoveries",
  [InboxItemKind.AUTOMATION_NEEDS_SETUP]: "Automations that need setup",
  [InboxItemKind.AUTOMATION_RUN_PAUSED]: "Paused automation runs",
  [InboxItemKind.AUTOMATION_DEFINITION_BROKEN]: "Broken workflow definitions",
  [InboxItemKind.WORKTREE_RECLAIM]: "Worktrees proposed for removal",
  [InboxItemKind.WORKTREE_MARKED]: "Worktrees marked to be reclaimed",
  [InboxItemKind.PERSONAL_FUNDING]: "Chats asking to use your own AI account",
  [InboxItemKind.ORG_PROVIDER_KEY_REJECTED]: "Organization AI keys that stopped working",
  [InboxItemKind.AUTOMATION_NO_ORG_ACCOUNT]: "Automations paused: no organization AI account",
  [InboxItemKind.AUTOMATIONS_ON_PERSONAL_ACCOUNTS]: "Automations on your own AI accounts",
  [InboxItemKind.NOTICE]: "Notices",
  [InboxItemKind.ML_REMEDIATION]: "ML remediation proposals",
  [InboxItemKind.ADMIN_ACTION_APPROVAL]: "Admin actions waiting for your approval",
  [InboxItemKind.GTM_REVIEW]: "GTM",
};

/** Section the items by kind, preserving category priority and each kind's server order. */
export function sectionInboxItems(items: InboxItemData[]): InboxSection[] {
  const byKind = new Map<InboxItemKind, InboxItemData[]>();
  for (const item of items) {
    const list = byKind.get(item.kind);
    if (list) list.push(item);
    else byKind.set(item.kind, [item]);
  }
  const priority = (section: InboxItemData[]) => section[0]?.category || InboxCategory.UNSPECIFIED;
  return [...byKind.entries()]
    .sort(([a, aItems], [b, bItems]) => priority(aItems) - priority(bItems) || a - b)
    .map(([kind, sectionItems]) => ({ kind, title: sectionTitle(kind, sectionItems), items: sectionItems }));
}

/**
 * A section's heading. To-dos an agent gave the user (ask_user task: true)
 * are question items, so they share the Questions section, which then says
 * so: "To-dos" when it holds only those, "Questions and to-dos" when both.
 */
function sectionTitle(kind: InboxItemKind, items: InboxItemData[]): string {
  if (kind === InboxItemKind.QUESTION) {
    const tasks = items.filter(isTaskItem).length;
    if (tasks === items.length) return "To-dos";
    if (tasks > 0) return "Questions and to-dos";
  }
  return SECTION_TITLE[kind] ?? "Other";
}

/** One row of a section: an item, or approvals a run asked for together. */
export type InboxRow =
  | { kind: "item"; item: InboxItemData }
  | { kind: "batch"; batchId: string; items: InboxItemData[] };

/**
 * Gather the approvals one run asked for together (the same batch id) into
 * one row, where the first of them stands; every other item is its own row.
 * A batch of one is just an item.
 */
export function groupApprovalBatches(items: InboxItemData[]): InboxRow[] {
  const batchOf = (item: InboxItemData) => (item.payload.case === "approval" ? item.payload.value.batchId : "");
  const sizes = new Map<string, number>();
  for (const item of items) {
    const batch = batchOf(item);
    if (batch) sizes.set(batch, (sizes.get(batch) ?? 0) + 1);
  }
  const rows: InboxRow[] = [];
  const batches = new Map<string, InboxItemData[]>();
  for (const item of items) {
    const batch = batchOf(item);
    if (!batch || (sizes.get(batch) ?? 0) < 2) {
      rows.push({ kind: "item", item });
      continue;
    }
    const members = batches.get(batch);
    if (members) {
      members.push(item);
      continue;
    }
    const first = [item];
    batches.set(batch, first);
    rows.push({ kind: "batch", batchId: batch, items: first });
  }
  return rows;
}

/** A finger-sized target on a touch screen; explicit px because rem renders at 87.5% here. */
const TOUCH_TARGET = "[@media(pointer:coarse)]:min-h-[44px]";

export function InboxView({ titled = true }: { titled?: boolean } = {}) {
  const scope = useInboxScope();
  const chooseScope = useInboxScopeStore((state) => state.setScope);
  // The shell's project, also on a cold load, where no context project is
  // selected yet (reliant#3445).
  const currentProject = useShellCurrentProject();
  const setScope = (next: InboxScope) => {
    chooseScope(next);
    // The shell shows every project: the list narrows only when it does too.
    if (next === "project" && currentProject && shellScopeNow().mode === "all") {
      navigateWithShellScope({ mode: "one", projectId: currentProject.id });
    }
  };
  const projectId = useInboxProjectId(currentProject?.id ?? null);
  const inbox = useInbox(projectId);
  const onDismiss = useDismissWithUndo();

  const items = useMemo(() => inbox.data?.items ?? [], [inbox.data]);
  const sections = useMemo(() => sectionInboxItems(items), [items]);
  const scoped = projectId !== undefined;
  const elsewhere = inbox.data?.otherProjectsCount ?? 0;
  const blockingElsewhere = scoped ? (inbox.data?.otherProjectsBlockingCount ?? 0) : 0;

  const subtitle = scoped ? `Waiting on you in ${currentProject?.name ?? "this project"}.` : "Waiting on you, across every project.";
  const header = titled ? (
    <PageHeader title="Inbox" subtitle={subtitle} className="mb-0" />
  ) : (
    <p className="text-sm text-muted-foreground">{subtitle}</p>
  );

  const toolbar = currentProject ? (
    <ScopeToggle scope={scope} projectName={currentProject.name} onChange={setScope} />
  ) : null;

  let body;
  if (inbox.isLoading) {
    body = (
      <Card padding="sm" aria-busy="true" aria-label="Loading inbox">
        <SkeletonLoader variant="list-item" count={4} />
      </Card>
    );
  } else if (inbox.isError) {
    body = (
      <Card padding="lg" role="alert">
        <p className="text-sm font-medium text-foreground">The inbox could not be loaded.</p>
        <p className="mt-1 text-sm text-muted-foreground">
          {inbox.error instanceof Error ? inbox.error.message : "Something went wrong."}
        </p>
        <Button className="mt-4" variant="outline" onClick={() => void inbox.refetch()}>
          Try again
        </Button>
      </Card>
    );
  } else if (items.length === 0) {
    // The success state: calm, nothing to do (§8.3). When scoped, say what
    // the other projects hold so "empty" is never a false all-clear.
    body = (
      <Card padding="lg">
        <p className="text-sm font-medium text-foreground">Nothing needs you{scoped ? " in this project" : ""}.</p>
        <p className="mt-1 text-sm text-muted-foreground">
          Approvals, questions and automation problems show up here.
        </p>
        {scoped && elsewhere > 0 && blockingElsewhere === 0 && (
          <Button className="mt-4" size="sm" variant="outline" onClick={() => setScope("all")}>
            {elsewhere} waiting in other projects
          </Button>
        )}
        {/* Nothing waiting is a calm state, and still a place to start (U6d). */}
        {/* The page's project, never the first cached one: that fallback is read
            once, so on a cold load it raced the project list (reliant#3445). */}
        <ProjectEmptyCtaRow learn="agents/chats" projectId={currentProject?.id} className="mt-4" testId="inbox-empty-cta" />
      </Card>
    );
  } else {
    body = (
      // `inbox-list`: the public demo's tour points here (src/demoLayer/tour.tsx).
      <div className="space-y-4" data-tour="inbox-list">
        {sections.map((section) => (
          <SectionCard
            key={section.kind}
            section={section}
            showProject={!scoped}
            onDismissRow={(item) => onDismiss([item], `“${subjectName(item)}”`)}
            onDismissBatch={(batch) => onDismiss(batch, `${batch.length} approvals for “${subjectName(batch[0]!)}”`)}
            onDismissAll={() =>
              onDismiss(section.items, `${section.items.length} ${section.title.toLowerCase()}`)
            }
          />
        ))}
        {(inbox.data?.truncated || (scoped && elsewhere > 0 && blockingElsewhere === 0)) && (
          <p className="text-xs text-muted-foreground">
            {inbox.data?.truncated && "More items are waiting than are shown. Clear some of these to see the rest. "}
            {scoped && elsewhere > 0 && blockingElsewhere === 0 && (
              <button
                type="button"
                onClick={() => setScope("all")}
                className={cn(
                  "font-medium text-foreground underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                  TOUCH_TARGET,
                )}
              >
                {elsewhere} more in other projects
              </button>
            )}
          </p>
        )}
      </div>
    );
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        {header}
        {toolbar}
      </div>
      {blockingElsewhere > 0 && (
        <BlockingElsewhereNote waiting={elsewhere} blocking={blockingElsewhere} onShowAll={() => setScope("all")} />
      )}
      {body}
      {inbox.data && (
        <FilteredOutNotes habitualCount={inbox.data.habitualCount} housekeepingCount={inbox.data.housekeepingCount} />
      )}
    </div>
  );
}

const noteLinkClass = cn(
  "font-medium text-foreground underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-sm",
  TOUCH_TARGET,
);

/**
 * Why the badge's number is higher than this list: it counts what blocks an
 * agent in every project, and the list shows one. Above the list, because an
 * approval left unanswered expires. It replaces the quieter "more in other
 * projects" line, which stays for when nothing elsewhere blocks an agent.
 */
function BlockingElsewhereNote({ waiting, blocking, onShowAll }: { waiting: number; blocking: number; onShowAll: () => void }) {
  return (
    <p className="px-1 text-ui text-muted-foreground" data-testid="inbox-blocking-elsewhere">
      <button type="button" onClick={onShowAll} className={noteLinkClass}>
        {waiting} waiting in other projects
      </button>
      . {blocking} {blocking === 1 ? "is" : "are"} holding up an agent, so the Inbox badge counts {blocking === 1 ? "it" : "them"} too.
    </p>
  );
}

/**
 * What the person's Inbox filters kept out (Settings → Notifications → Inbox),
 * said once, quietly, with where it is instead: an automation that keeps
 * failing is on the Automations page, a machine's housekeeping on its
 * sandbox's page. Not a warning: nothing here is new.
 */
function FilteredOutNotes({ habitualCount, housekeepingCount }: { habitualCount: number; housekeepingCount: number }) {
  const mobile = useSurface() === "mobile";
  if (habitualCount <= 0 && housekeepingCount <= 0) return null;
  return (
    <div className="space-y-1 px-1 text-xs text-muted-foreground" data-testid="inbox-filtered-notes">
      {habitualCount > 0 && (
        <p data-testid="inbox-habitual-note">
          {habitualCount} {habitualCount === 1 ? "automation keeps" : "automations keep"} failing —{" "}
          {/* Automations are configured on desktop only. */}
          {mobile ? (
            "see Automations on desktop"
          ) : (
            <>
              see{" "}
              <Link to={automationsPath()} className={noteLinkClass}>
                Automations
              </Link>
            </>
          )}
        </p>
      )}
      {housekeepingCount > 0 && (
        <p data-testid="inbox-housekeeping-note">
          <Link to={mobile ? mobileMachinesPath() : sandboxesPath()} className={noteLinkClass}>
            {housekeepingCount} housekeeping {housekeepingCount === 1 ? "item" : "items"} on your sandboxes
          </Link>
        </p>
      )}
    </div>
  );
}

function ScopeToggle({
  scope,
  projectName,
  onChange,
}: {
  scope: InboxScope;
  projectName: string;
  onChange: (scope: InboxScope) => void;
}) {
  const option = (value: InboxScope, label: string, title?: string) => (
    <button
      type="button"
      role="radio"
      aria-checked={scope === value}
      onClick={() => onChange(value)}
      title={title}
      className={cn(
        "h-7 max-w-48 truncate rounded px-2.5 text-xs font-medium transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ring",
        "[@media(pointer:coarse)]:h-[44px] [@media(pointer:coarse)]:px-3.5 [@media(pointer:coarse)]:text-sm",
        scope === value ? "bg-card text-foreground shadow-sm" : "text-muted-foreground hover:text-foreground",
      )}
    >
      {label}
    </button>
  );
  return (
    <div role="radiogroup" aria-label="Show items from" className="inline-flex rounded-md border border-border/60 bg-background p-0.5">
      {option("project", projectName, `Only ${projectName}`)}
      {option("all", "All projects")}
    </div>
  );
}

function SectionCard({
  section,
  showProject,
  onDismissRow,
  onDismissBatch,
  onDismissAll,
}: {
  section: InboxSection;
  showProject: boolean;
  onDismissRow: (item: InboxItemData) => void;
  onDismissBatch: (items: InboxItemData[]) => void;
  onDismissAll: () => void;
}) {
  const headingId = `inbox-section-${section.kind}`;
  const rows = useMemo(() => groupApprovalBatches(section.items), [section.items]);
  return (
    <section aria-labelledby={headingId} data-testid={`inbox-section-${section.kind}`}>
      <div className="mb-1.5 flex items-center justify-between gap-3 px-1">
        <h2 id={headingId} className="text-xs font-semibold text-muted-foreground">
          {section.title}
          <span className="ml-1.5 tabular-nums text-muted-foreground/80">{section.items.length}</span>
        </h2>
        {section.items.length > 1 && (
          <button
            type="button"
            onClick={onDismissAll}
            className={cn(
              "rounded px-1.5 text-xs text-muted-foreground transition-colors hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring",
              TOUCH_TARGET,
            )}
          >
            Dismiss all
          </button>
        )}
      </div>
      <Card padding="none" className="overflow-hidden">
        <ul aria-labelledby={headingId} className="divide-y divide-border/60">
          {rows.map((row) =>
            row.kind === "batch" ? (
              <InboxApprovalBatch
                key={row.batchId}
                items={row.items}
                showProject={showProject}
                onDismissRow={onDismissRow}
                onDismissAll={onDismissBatch}
              />
            ) : (
              <InboxItem key={row.item.itemId} item={row.item} showProject={showProject} onDismiss={onDismissRow} />
            ),
          )}
        </ul>
      </Card>
    </section>
  );
}
