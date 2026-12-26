/**
 * The Setup Guide: a small floating pill ("Get started · 3/8") on every page
 * of the one shell, that opens into a readable panel of the app's first steps,
 * in two groups (checklistItems.ts). The shell frame mounts it (Layout/shell/AppShell.tsx),
 * so it is wherever the nav is: chats, Projects, an app's console, Workflows,
 * Settings. Never on the phone surface, the workflow builder or onboarding.
 *
 * WHERE IT SITS. The bottom-right corner, 16px in, lifted above whatever must
 * stay clickable under it: the composer (`[data-onboarding='chat-input']`)
 * and any bar marked `data-guide-clear` (a page's sticky action bar, the
 * shell's footer with the call's rows). It measures them (useGuideClearance),
 * so a composer that grows as you type pushes the guide up instead of being
 * covered. Toasts are top-centre, page actions are in the page header: the
 * corner holds neither.
 *
 * OPEN AND CLOSED. Collapsed it is the pill; expanded, a panel above the
 * same corner, as tall as the room above the composer allows. The panel is a
 * popover: Escape, a click outside it, or running one of its items puts it
 * back to the pill, so it only covers the page while the person is reading
 * it. ✕ dismisses the guide (Help › Show setup guide brings it back). Open,
 * collapsed and dismissed are the store's `panelState`, kept across reloads
 * and devices; a new account finds it open (the store's loadState). A finished
 * guide retires itself.
 *
 * Reliant only: the checklist's state lives in Reliant's settings rows, so the
 * forge shell (local tour storage, no settings service) never shows it.
 */

import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react";
import { ArrowUpRight, Calendar, CheckCircle2, ChevronDown, ChevronRight, Circle, X } from "lucide-react";

import { cn } from "../../lib/utils";
import { trackEvent } from "../../lib/analytics";
import { BOOK_DEMO_URL } from "../../lib/bookDemoLink";
import { isPhoneViewport } from "../../lib/mobileRedirect";
import { homePath, projectsHref, sandboxesPath, settingsPath } from "@/lib/paths";
import { getOrgScope } from "@/lib/orgScope";
import { queryClient } from "../../lib/query-client";
import { projectServiceKeys } from "../../hooks/project-service-hooks_gen";
import type { ListProjectsWithAppsResponse } from "../../gen/reliant/v1/project_pb";
import { catalogFromResponse, isScheduledForDeletion, rowApps } from "../../services/projects/catalog";
import { consolePath } from "../Forge/Console/paths";
import { START_APP } from "../Apps/appStart";
import { chatSetupNeeded, chatSetupPath, type ChatSetup } from "../OnboardingFlow/onboardingGatePolicy";
import { useChatSetup } from "../OnboardingFlow/useChatSetup";
import ProgressBar from "../forge-ui/progress_bar";
import { useAuthStore } from "../../store/authStore";
import { useApiKeySetupStore } from "../../store/apiKeySetupStore";
import { openAddProject } from "../../store/addProjectDialogStore";
import { useOnboardingChecklistStore } from "../../store/onboardingChecklistStore";
import { activeChecklistItems, CHECKLIST_GROUPS } from "./checklistItems";
import { TOP_CLEAR_PX, useGuideClearance } from "./guideClearance";
import type { ChecklistItem, ChecklistItemId } from "./types";
import { getTourStorage } from "./tourShell";
import { requestChatInputFocus } from "./checklistRequests";
import { useWelcomeOnScreen } from "./welcomeOnScreen";

// ─── Action Handlers ──────────────────────────────────────────────────────────

// Navigation comes in from the shell (`onNavigate`: a narrow window's nav
// drawer closes on it), so this stays a pure switch with no router references.
interface ItemActionDeps {
  navigate: (href: string) => void;
  openTours: () => void;
  /** What chats need from the person (useChatSetup): with no machine, a repository has nowhere to go. */
  setup?: ChatSetup;
  /** A deployed app of the org's, when the catalog the shell read holds one (useDeployedApp). */
  deployedApp?: string | null;
  /** Whether "Deploy an app" is done: there is an app, even if the catalog isn't read yet. */
  hasDeployed?: boolean;
}

/** "Build an app" is a chat with the starter text in the composer (Apps/appStart.ts). */
const deployStartPath = () => `${homePath()}?start=${START_APP}`;

/** Where each item takes you. Doing the thing there is what completes it, never this click. */
export function runChecklistItem(id: ChecklistItemId, deps: ItemActionDeps) {
  switch (id) {
    case "connect-machine":
      deps.navigate(sandboxesPath());
      break;
    case "add-api-key":
      useApiKeySetupStore.getState().openModal();
      break;
    case "start-chat":
      // Off the chat (an app's console, Projects), the chat home's composer.
      if (!requestChatInputFocus()) deps.navigate(homePath());
      break;
    case "add-repo":
      // With no machine there is nowhere to clone to: connecting one comes first.
      if (deps.setup && chatSetupNeeded(deps.setup)) {
        deps.navigate(chatSetupPath(deps.setup));
        break;
      }
      // Add project opens over any route; clone is the GitHub path.
      openAddProject("clone");
      break;
    case "deploy-app":
      deps.navigate(deployStartPath());
      break;
    case "add-domain":
      // A domain serves an app: its Domains page, or deploy one first.
      if (deps.deployedApp) deps.navigate(consolePath(deps.deployedApp, { kind: "domains" }));
      else deps.navigate(deps.hasDeployed ? projectsHref("apps") : deployStartPath());
      break;
    case "invite-teammate":
      deps.navigate(settingsPath("member-permissions"));
      break;
    case "take-product-tour":
      deps.openTours();
      break;
  }
}

// ─── Deployed App ─────────────────────────────────────────────────────────────

/** The first deployed app in the catalogs the shell has read for the tab's org. */
function cachedDeployedApp(): string | null {
  const { orgId } = getOrgScope();
  const catalogs = queryClient.getQueriesData<ListProjectsWithAppsResponse>({
    queryKey: projectServiceKeys.listProjectsWithApps.all,
  });
  for (const [, response] of catalogs) {
    if (!response?.projects || (orgId && response.orgId && response.orgId !== orgId)) continue;
    const app = catalogFromResponse(response)
      .rows.flatMap(rowApps)
      .find((a) => !!a.hosted?.lastDeployedAt && !isScheduledForDeletion(a));
    if (app) return app.name;
  }
  return null;
}

const subscribeToQueries = (onChange: () => void) => queryClient.getQueryCache().subscribe(onChange);
const noDeployedApp = () => null;

/** Cache only: the guide reads nothing of its own for this. Idle while closed. */
function useDeployedApp(enabled: boolean): string | null {
  return useSyncExternalStore(subscribeToQueries, enabled ? cachedDeployedApp : noDeployedApp);
}

// ─── Visibility ───────────────────────────────────────────────────────────────

/** Signed in, Reliant's settings storage (never the forge shell) and the checklist's state loaded. */
function useGuideEligible(): boolean {
  const user = useAuthStore((state) => state.user);
  const isInitialized = useOnboardingChecklistStore((state) => state.isInitialized);
  return !!user && isInitialized && getTourStorage().kind === "settings";
}

/** Whether every item that applies here is done (activeChecklistItems). */
function useAllDone(): boolean {
  const completedItems = useOnboardingChecklistStore((state) => state.completedItems);
  return activeChecklistItems().every((item) => completedItems.has(item.id));
}

/** Whether the guide shows: eligible, not dismissed, and work left. */
export function useSetupGuideVisible(): boolean {
  const eligible = useGuideEligible();
  const panelState = useOnboardingChecklistStore((state) => state.panelState);
  const allDone = useAllDone();
  return eligible && panelState !== "dismissed" && !allDone;
}

/**
 * Whether a dismissed guide can come back (the Help row's "Show setup guide"):
 * the same gates, dismissed, with work still left.
 */
export function useSetupGuideRevivable(): boolean {
  const eligible = useGuideEligible();
  const panelState = useOnboardingChecklistStore((state) => state.panelState);
  const allDone = useAllDone();
  return eligible && panelState === "dismissed" && !allDone;
}

// ─── Placement ────────────────────────────────────────────────────────────────
// The corner, shared with the public demo's card (guideClearance.ts).
export { GUIDE_CLEAR_SELECTOR, guideBottom } from "./guideClearance";

// ─── Progress Ring (SVG) ──────────────────────────────────────────────────────

function ProgressRing({ percentage, size = 16, strokeWidth = 2 }: { percentage: number; size?: number; strokeWidth?: number }) {
  const radius = (size - strokeWidth) / 2;
  const circumference = 2 * Math.PI * radius;
  const offset = circumference - (percentage / 100) * circumference;
  return (
    <svg width={size} height={size} className="shrink-0 -rotate-90" viewBox={`0 0 ${size} ${size}`} aria-hidden="true">
      <circle cx={size / 2} cy={size / 2} r={radius} fill="none" stroke="hsl(var(--border))" strokeWidth={strokeWidth} />
      <circle
        cx={size / 2}
        cy={size / 2}
        r={radius}
        fill="none"
        stroke="hsl(var(--primary))"
        strokeWidth={strokeWidth}
        strokeDasharray={circumference}
        strokeDashoffset={offset}
        strokeLinecap="round"
        className="transition-all duration-500 ease-out motion-reduce:transition-none"
      />
    </svg>
  );
}

// ─── Checklist Item Row ───────────────────────────────────────────────────────

const FOCUS_INSET = "focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring";
const ICON_BUTTON =
  "inline-flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring";

function ChecklistItemRow({
  item,
  isComplete,
  isNext,
  note,
  onAction,
}: {
  item: ChecklistItem;
  isComplete: boolean;
  /** The first item left in its group: it carries its description; the others keep it as a tooltip. */
  isNext: boolean;
  /** What has to happen first, shown whether or not the description is. */
  note?: string;
  onAction: (item: ChecklistItem) => void;
}) {
  if (isComplete) {
    return (
      <li
        className="flex min-h-[var(--row-h)] items-center gap-2.5 rounded-md px-2 text-ui text-muted-foreground"
        data-testid={`setup-guide-item-${item.id}`}
        data-complete="true"
      >
        <CheckCircle2 className="size-4 shrink-0 text-success-ink" aria-hidden="true" />
        <span className="min-w-0 flex-1">
          {item.title}
          <span className="sr-only"> (done)</span>
        </span>
      </li>
    );
  }
  return (
    <li>
      <button
        type="button"
        onClick={() => onAction(item)}
        title={isNext ? undefined : item.description}
        data-testid={`setup-guide-item-${item.id}`}
        className={cn(
          "group/item flex min-h-[var(--row-h)] w-full items-start gap-2.5 rounded-md px-2 py-1.5 text-left text-ui text-foreground transition-colors hover:bg-foreground/5",
          FOCUS_INSET,
        )}
      >
        <Circle className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1">
          <span className={cn("block", isNext && "font-medium")}>{item.title}</span>
          {note && <span className="mt-0.5 block text-meta text-muted-foreground">{note}</span>}
          {isNext && <span className="mt-0.5 block text-meta text-muted-foreground">{item.description}</span>}
        </span>
        <ChevronRight
          className="mt-0.5 size-4 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover/item:opacity-100 group-focus-visible/item:opacity-100"
          aria-hidden="true"
        />
      </button>
    </li>
  );
}

// ─── Main Component ───────────────────────────────────────────────────────────

export function OnboardingChecklist({
  onNavigate,
  onOpenTours,
}: {
  /** The shell's navigate (a narrow window's nav drawer closes on it). */
  onNavigate: (href: string) => void;
  /** Opens the journey picker on the page on screen (`?tour=pick:menu`). */
  onOpenTours: () => void;
}) {
  // A phone has its own surface, with no shell; a desktop window this narrow is handed to it.
  const visible = useSetupGuideVisible() && !isPhoneViewport();
  const completedItems = useOnboardingChecklistStore((state) => state.completedItems);
  const panelState = useOnboardingChecklistStore((state) => state.panelState);
  const setPanelState = useOnboardingChecklistStore((state) => state.setPanelState);
  const bottom = useGuideClearance(visible);
  const rootRef = useRef<HTMLDivElement>(null);
  // Beside the first-run welcome it waits as the pill, unless the person opens it there (welcomeOnScreen.ts).
  const welcoming = useWelcomeOnScreen((state) => state.onScreen);
  const [openedHere, setOpenedHere] = useState(false);
  const expanded = panelState === "expanded" && (!welcoming || openedHere);
  const collapse = useCallback(() => {
    setOpenedHere(false);
    void setPanelState("collapsed");
  }, [setPanelState]);
  const setup = useChatSetup();
  const deployedApp = useDeployedApp(visible && expanded);
  const hasDeployed = completedItems.has("deploy-app");

  // A popover: Escape, or a press outside it, puts it back to the pill.
  useEffect(() => {
    if (!visible || !expanded) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !event.defaultPrevented) collapse();
    };
    const onPointerDown = (event: PointerEvent) => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) collapse();
    };
    window.addEventListener("keydown", onKeyDown);
    document.addEventListener("pointerdown", onPointerDown, true);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("pointerdown", onPointerDown, true);
    };
  }, [visible, expanded, collapse]);

  if (!visible) return null;

  const items = activeChecklistItems();
  const completed = items.filter((item) => completedItems.has(item.id)).length;
  const total = items.length;
  const percentage = total === 0 ? 100 : Math.round((completed / total) * 100);
  // Each group spells out its first open item, so Reliant Cloud explains itself
  // before the setup above it is finished.
  const groups = CHECKLIST_GROUPS.map((group) => {
    const rows = items.filter((item) => item.group === group.id);
    return { ...group, rows, next: rows.find((item) => !completedItems.has(item.id)) };
  }).filter((group) => group.rows.length > 0);

  const onAction = (item: ChecklistItem) => {
    // The click is not the completion: the item completes on its own signal (checklistItems.ts).
    trackEvent("checklist_step_clicked", { stepId: item.id, stepName: item.title, stepsCompleted: completed, totalSteps: total });
    collapse();
    runChecklistItem(item.id, { navigate: onNavigate, openTours: onOpenTours, setup, deployedApp, hasDeployed });
  };

  const dismiss = (
    <button
      type="button"
      onClick={() => void setPanelState("dismissed")}
      aria-label="Dismiss setup guide"
      title="Dismiss (Help › Show setup guide brings it back)"
      className={ICON_BUTTON}
    >
      <X className="size-3.5" aria-hidden="true" />
    </button>
  );

  return (
    <div
      ref={rootRef}
      className="fixed right-4 z-40 flex max-w-[calc(100vw-2rem)] flex-col items-end font-sans"
      style={{ bottom }}
      data-testid="setup-guide"
      data-tour="setup-guide"
      data-state={expanded ? "expanded" : "collapsed"}
    >
      {expanded ? (
        <section
          aria-label="Setup guide"
          className="flex w-[22.5rem] max-w-full flex-col rounded-xl border border-border bg-popover text-popover-foreground shadow-xl animate-in fade-in slide-in-from-bottom-2 duration-150 motion-reduce:animate-none"
          style={{ maxHeight: `min(34rem, calc(100dvh - ${bottom + TOP_CLEAR_PX}px))` }}
        >
          <header className="shrink-0 border-b border-border-subtle px-4 pb-3 pt-3">
            <div className="flex items-center gap-1">
              <h2 className="min-w-0 flex-1 text-section">Get started</h2>
              <button type="button" onClick={collapse} aria-label="Collapse setup guide" className={ICON_BUTTON}>
                <ChevronDown className="size-4" aria-hidden="true" />
              </button>
              {dismiss}
            </div>
            <p className="mb-2 text-meta text-muted-foreground">
              {completed} of {total} done
            </p>
            {/* .forge-ui on the bar itself: its fill is forge's `accent`, which is
                the action color only inside that scope (index.css). */}
            <ProgressBar value={percentage} variant="default" size="sm" ariaLabel="Setup progress" className="forge-ui" />
          </header>
          {/* Only the list scrolls, inside the room above the composer; header and footer stay. */}
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-2" data-testid="setup-guide-items">
            {groups.map((group) => (
              <div key={group.id} data-testid={`setup-guide-group-${group.id}`} className="pt-2 first:pt-0">
                <h3 id={`setup-guide-group-${group.id}`} className="px-2 py-1 text-meta font-medium text-muted-foreground">
                  {group.title}
                </h3>
                <ul aria-labelledby={`setup-guide-group-${group.id}`} className="space-y-0.5">
                  {group.rows.map((item) => (
                    <ChecklistItemRow
                      key={item.id}
                      item={item}
                      isComplete={completedItems.has(item.id)}
                      isNext={item.id === group.next?.id}
                      note={item.id === "add-domain" && !deployedApp && !hasDeployed ? "Deploy an app first." : undefined}
                      onAction={onAction}
                    />
                  ))}
                </ul>
              </div>
            ))}
          </div>
          <footer className="shrink-0 border-t border-border-subtle px-2 py-1.5">
            <a
              href={BOOK_DEMO_URL}
              target="_blank"
              rel="noopener noreferrer"
              className={cn(
                "no-color flex h-8 items-center gap-2 rounded-md px-2 text-meta text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground",
                FOCUS_INSET,
              )}
            >
              <Calendar className="size-3.5 shrink-0" aria-hidden="true" />
              <span className="min-w-0 flex-1">Book a demo</span>
              <ArrowUpRight className="size-3.5 shrink-0" aria-hidden="true" />
            </a>
          </footer>
        </section>
      ) : (
        <div className="flex h-9 items-center gap-0.5 rounded-full border border-border bg-popover pl-1 pr-1 text-popover-foreground shadow-lg">
          <button
            type="button"
            onClick={() => {
              setOpenedHere(true);
              void setPanelState("expanded");
            }}
            aria-expanded={false}
            aria-label={`Get started, ${completed} of ${total} done`}
            data-testid="setup-guide-toggle"
            className="flex h-7 items-center gap-2 rounded-full pl-2 pr-2 text-ui font-medium transition-colors hover:bg-foreground/5 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <ProgressRing percentage={percentage} />
            <span>Get started</span>
            <span className="text-meta font-normal tabular-nums text-muted-foreground">· {completed}/{total}</span>
          </button>
          {dismiss}
        </div>
      )}
    </div>
  );
}
