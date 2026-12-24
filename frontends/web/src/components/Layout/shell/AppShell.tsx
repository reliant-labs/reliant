// Copyright (c) 2026 Reliant Labs

/**
 * THE ONE SHELL (U6, control-plane docs/design/unified-shell-and-projects.md
 * §4): one frame and one left nav around every app page — chats, the Inbox,
 * Projects, Workflows, an app's console, Usage, Settings — so moving between
 * them never remounts the nav (its scroll, its open groups, its chat list).
 *
 * WHERE IT MOUNTS. Above the route outlet, in the root route's component
 * (routes.tsx RootShell), deciding from the matched routes whether the page
 * on screen is an app page. It is not a layout route: a new parent between the
 * root and `_app` / `_authenticated` would rename their route ids, which the
 * keyboard host, `useSearch({ from: '/_app' })` and the onboarding route read.
 * And the two layouts are siblings, so a frame inside each would remount the
 * nav on every move between a chat and any other page.
 *
 * WHAT IT IS ON. Signed in, on the desktop surface, under one of the two app
 * layouts — never /auth, /onboarding, the phone's /m/* or the workflow builder
 * (its own full-screen chrome). The dev previews wear the same frame with
 * their own nav and a fixed session (Forge/__preview__/PreviewShellFrame). The same
 * rule as the keyboard host's (Shortcuts/ShortcutHost.tsx),
 * read from the same rendered matches. Off it, the frame renders nothing of its own and
 * its children sit where they always did (`display: contents`), so turning it
 * on or off never remounts the page under it.
 *
 * THE NAV'S POSITIONS. Docked beside the page (resizable, its width kept);
 * collapsed (Header's toggle, the shortcut) it slides over the page from the
 * left edge while hovered; on a narrow window it is a drawer the page header's
 * toggle opens. It is ONE element in all three: only its positioning changes.
 */

import { Suspense, useCallback, useEffect, useMemo, type ComponentType, type ReactNode } from "react";
import { useNavigate, useRouterState } from "@tanstack/react-router";
import { Menu } from "lucide-react";

import Tooltip from "@/components/forge-ui/tooltip";
import { useNarrowViewport } from "@/hooks/useNarrowViewport";
import { useShortcutHost } from "@/hooks/useShortcutHost";
import { useSidebarOverlay } from "@/hooks/useSidebarOverlay";
import { useTitleBarChrome, type UseTitleBarChromeResult } from "@/hooks/useTitleBarChrome";
import { useWindowZoom } from "@/hooks/useWindowZoom";
import { runsPath } from "@/lib/paths";
import type { RunsSearch } from "@/routeSchemas";
import { useSignedIn } from "@/lib/session";
import { cn } from "@/lib/utils";
import { useShortcutLabel } from "@/store/shortcutsStore";
import { useWorkspaceStateStore } from "@/store/workspaceStateStore";

import { pickerParam } from "../../Onboarding/tourParam";
import { ResizableSidebar } from "../ResizableSidebar";
import type { NavigateOptions } from "../sidebar/NavRenderer";
import { holdNavDrawerOpen, navDrawerHeld, releaseNavDrawerHold } from "../sidebar/navDrawerHold";
import { ShellTitleBrand } from "../sidebar/shellBrand";
import { ShellFrameContext, shellFrameScope, toggleShellNav, useNavDrawer, useShellFrame, type ShellFrame } from "./shellFrame";

// ── The frame ───────────────────────────────────────────────────────────────

/**
 * What the frame hands its nav body: the page on screen, and the frame's
 * navigation, wired to the router, the drawer and the keyboard host.
 */
export interface ShellNavProps {
  /** The page on screen (the router's): which row is current, which app is open. */
  pathname: string;
  /** The page's search, carried by the rows that keep a scope (`?project=`, `?env=`). */
  search: Record<string, unknown>;
  /** Opens a page; `drill` keeps a narrow window's drawer open on the area's rows. */
  onNavigate: (href: string, options?: NavigateOptions) => void;
  /** Opens the Runs tab with filters (the Workflows row's live pill). */
  onOpenRuns?: (search?: RunsSearch) => void;
  /** Opens chat search over the page on screen (the keyboard host's). */
  onOpenChatSearch?: () => void;
  /** Opens the journey picker over the page on screen (Help › Take a tour). */
  onOpenTours?: () => void;
}

/** What the frame hands the Setup Guide that floats over its pages. */
export interface ShellGuideProps {
  /** Opens a page (a narrow window's nav drawer closes on it). */
  onNavigate: (href: string) => void;
  /** Opens the journey picker over the page on screen. */
  onOpenTours: () => void;
}

export interface AppShellFrameProps {
  /**
   * The nav body, the column under the macOS title strip. The host chooses it:
   * the app passes its own (routes.tsx `AppNav`, the lazy Layout/Sidebar), so
   * the frame never imports the app's nav and a host with another nav (the
   * public demo) can wear the same frame. A lazy component loads with the
   * first shell page, not with the entry chunk.
   */
  nav: ComponentType<ShellNavProps>;
  /**
   * The Setup Guide over every shell page, except while a tour is open: the
   * app passes its own (routes.tsx `AppSetupGuide`, the lazy
   * Onboarding/OnboardingChecklist), so the frame never imports the app's
   * onboarding; a host with nothing to set up (the public demo) passes none.
   */
  guide?: ComponentType<ShellGuideProps>;
  /** Public, read-only hosts may draw the frame without impersonating an authenticated session.
   * This affects presentation only: it grants no session or keyboard-host capabilities. */
  publicPreview?: boolean;
  /**
   * Draw the frame whatever routes are matched. For a dev preview harness that
   * renders one console screen at a route of its own, outside the app's
   * layouts (Forge/__preview__/PreviewShellFrame.tsx ConsolePreviewFrame).
   * Omitted, the matched routes decide, as for every app page.
   */
  always?: boolean;
  /** A row under every page (the app's: a voice call whose chat is not on screen). */
  footer?: ReactNode;
  children: ReactNode;
}

export function AppShellFrame({ nav, guide, publicPreview = false, always = false, footer, children }: AppShellFrameProps) {
  // The RENDERED matches, like the keyboard host: mid-navigation the location
  // already names the destination while the page on screen is still the old one.
  const pathname = useRouterState({
    select: (s) => s.matches[s.matches.length - 1]?.pathname ?? s.location.pathname,
  });
  const routeIds = useRouterState({ select: (s) => s.matches.map((match) => match.routeId).join(" ") });
  const signedIn = useSignedIn();
  const inShell = always || shellFrameScope({ routeIds: routeIds.split(" "), pathname, signedIn: signedIn || publicPreview });

  const expanded = useWorkspaceStateStore((state) => state.leftSidebarExpanded);
  const narrow = useNarrowViewport();
  const drawerOpen = useNavDrawer((state) => state.open);
  const setDrawerOpen = useNavDrawer((state) => state.setOpen);
  const docked = inShell && expanded && !narrow;
  // Collapsed on a wide window: the nav slides in while the left edge (then the nav) is hovered.
  const overlay = useSidebarOverlay({ isSidebarExpanded: !inShell || docked || narrow });
  const shown = docked || (narrow ? drawerOpen : overlay.isSidebarHovered);

  // A drawer closes when a row in it opens a page (unless the row drilled into
  // Agents or Observability: navDrawerHold), and when the window widens.
  // A drill that crossed from the phone's own screens (Mobile/MobileNavDrawer)
  // onto a shell page opens this drawer on the area's rows instead.
  useEffect(() => {
    setDrawerOpen(navDrawerHeld() && narrow);
    // `narrow` is read, not watched: widening closes the drawer below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pathname, setDrawerOpen]);
  useEffect(() => setDrawerOpen(false), [narrow, setDrawerOpen]);
  useEffect(() => {
    if (!narrow || !drawerOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !event.defaultPrevented) setDrawerOpen(false);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [narrow, drawerOpen, setDrawerOpen]);

  // One fullscreen subscription for the frame: the strip and the scope row
  // read the same answer, so the brand moves between them in one render.
  const chrome = useTitleBarChrome();
  const titleStrip = inShell && chrome.isMac && !chrome.isFullscreen;
  const frame = useMemo<ShellFrame>(() => ({ inShell, navDocked: docked, titleStrip }), [inShell, docked, titleStrip]);

  return (
    <ShellFrameContext.Provider value={frame}>
      <div
        className={inShell ? "relative flex h-dvh w-full overflow-hidden bg-background" : "contents"}
        data-shell-frame={inShell ? (docked ? "docked" : "floating") : undefined}
      >
        {inShell && !docked && !narrow && (
          <div
            aria-hidden="true"
            className="absolute inset-y-0 left-0 z-40 w-2"
            onMouseEnter={overlay.handleSidebarMouseEnter}
            onMouseLeave={overlay.handleSidebarMouseLeave}
          />
        )}
        {inShell && narrow && drawerOpen && (
          <div aria-hidden="true" className="absolute inset-0 z-40 bg-background/60" onClick={() => setDrawerOpen(false)} />
        )}
        {inShell && (
          <div
            data-testid="shell-nav"
            data-state={docked ? "docked" : shown ? "open" : "closed"}
            inert={!shown}
            className={
              docked
                ? "relative flex h-full shrink-0"
                : cn(
                    "absolute inset-y-0 left-0 z-50 flex h-full shadow-2xl transition-transform duration-200 ease-out motion-reduce:transition-none",
                    shown ? "translate-x-0" : "-translate-x-full",
                    // A phone's drawer: 44px touch rows, as the phone's own drawer has (Mobile/MobileNavDrawer).
                    narrow && "[--row-h:2.75rem]",
                  )
            }
            onMouseEnter={!docked && !narrow ? overlay.handleOverlayMouseEnter : undefined}
            onMouseLeave={!docked && !narrow ? overlay.handleOverlayMouseLeave : undefined}
          >
            <ResizableSidebar storageKey="chat-sidebar-width">
              {/* The id is how the right panels leave room for the nav; only a docked nav takes any. */}
              <div id={docked ? "layout-left-sidebar" : undefined} className="flex h-full flex-col">
                <Suspense fallback={null}>
                  <ShellNav nav={nav} chrome={chrome} />
                </Suspense>
              </div>
            </ResizableSidebar>
          </div>
        )}
        {/* The shell's ONE main landmark: pages inside it render their body as a plain region (PageMain). */}
        <div role={inShell ? "main" : undefined} className={inShell ? "flex h-full min-w-0 flex-1 flex-col" : "contents"} data-testid={inShell ? "shell-main" : undefined}>
          {/* The page keeps the full height it asks for, less the footer's row when there is one. */}
          <div className={inShell ? "flex min-h-0 flex-1 flex-col" : "contents"}>{children}</div>
          {/* Over the page: one that fills the window (a loading screen, a full-page error) must not cover it, nor may the Setup Guide. */}
          {footer && <div data-guide-clear={inShell || undefined} className={inShell ? "relative z-40 shrink-0" : "contents"}>{footer}</div>}
        </div>
        {inShell && guide && (
          <Suspense fallback={null}>
            <ShellSetupGuide guide={guide} />
          </Suspense>
        )}
      </div>
    </ShellFrameContext.Provider>
  );
}

/** The journey picker, opened over the page on screen: `?tour=` on its own search (Onboarding/JOURNEYS.md). */
function useOpenTours(): () => void {
  const navigate = useNavigate();
  return useCallback(() => {
    releaseNavDrawerHold();
    useNavDrawer.getState().setOpen(false);
    void navigate({ search: ((prev: Record<string, unknown>) => ({ ...prev, tour: pickerParam("menu") })) as never });
  }, [navigate]);
}

/**
 * The host's Setup Guide (the app's: Onboarding/OnboardingChecklist.tsx) floats
 * over every shell page, except while a tour is open: the tour's spotlights are
 * the guide then.
 */
function ShellSetupGuide({ guide: SetupGuide }: { guide: ComponentType<ShellGuideProps> }) {
  const navigate = useNavigate();
  const tourOpen = useRouterState({ select: (s) => (s.location.search as { tour?: unknown }).tour != null });
  const onOpenTours = useOpenTours();
  const onNavigate = useCallback(
    (href: string) => {
      releaseNavDrawerHold();
      useNavDrawer.getState().setOpen(false);
      void navigate({ href });
    },
    [navigate],
  );
  if (tourOpen) return null;
  return <SetupGuide onNavigate={onNavigate} onOpenTours={onOpenTours} />;
}

/**
 * Where the strip's content starts, in screen points: past the traffic lights
 * (electron window-config.js puts them at x 12, about 54pt wide), with the
 * same clearance as the page header's (useTitleBarChrome `trafficLightPadding`).
 */
const TRAFFIC_LIGHTS_INSET_PT = 80;

/** The nav, wired to the router and the keyboard host. */
function ShellNav({ nav: Nav, chrome }: { nav: ComponentType<ShellNavProps>; chrome: UseTitleBarChromeResult }) {
  const navigate = useNavigate();
  const shortcutHost = useShortcutHost();
  const location = useRouterState({ select: (s) => s.location });
  const { dragRegionStyle, noDragRegionStyle } = chrome;
  const { navDocked, titleStrip } = useShellFrame();
  const zoom = useWindowZoom();
  const toggleShortcut = useShortcutLabel("toggleSidebar");

  // A destination closes the narrow window's drawer, even one that is the page
  // already on screen; a drill-in keeps it open to show the area's rows.
  const onNavigate = useCallback(
    (href: string, options?: NavigateOptions) => {
      if (options?.drill) holdNavDrawerOpen();
      else {
        releaseNavDrawerHold();
        useNavDrawer.getState().setOpen(false);
      }
      void navigate({ href });
    },
    [navigate],
  );
  const onOpenChatSearch = useCallback(() => void shortcutHost?.run("onChatSearch"), [shortcutHost]);
  const onOpenTours = useOpenTours();

  return (
    <>
      {/* macOS draws its traffic lights over the nav's top-left: a strip that
          moves the window, with the brand after the lights (sidebar/shellBrand.tsx)
          and the way to hide the nav at its right. The lights are drawn in
          screen points and do not zoom, so the brand's inset is divided by the
          page's zoom: it clears them at every zoom level. */}
      {titleStrip && (
        <div
          className="flex h-[var(--shell-bar-h)] shrink-0 select-none items-center gap-2 pr-2"
          style={{ ...dragRegionStyle, paddingLeft: `${TRAFFIC_LIGHTS_INSET_PT / zoom}px` }}
          data-testid="shell-title-strip"
        >
          <div className="flex min-w-0 flex-1 items-center overflow-hidden">
            <ShellTitleBrand />
          </div>
          {navDocked && (
            <Tooltip content={toggleShortcut ? `Hide sidebar (${toggleShortcut})` : "Hide sidebar"} side="bottom" delay={300}>
              <button
                type="button"
                onClick={toggleShellNav}
                aria-label="Hide sidebar"
                // The header's toggle steps aside for this one (Header.tsx), so the tour points here then.
                data-tour="header-sidebar-toggle"
                style={noDragRegionStyle}
                className="inline-flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <Menu className="size-4" aria-hidden="true" />
              </button>
            </Tooltip>
          )}
        </div>
      )}
      <Nav
        pathname={location.pathname}
        search={location.search as Record<string, unknown>}
        onNavigate={onNavigate}
        onOpenRuns={(search) => void navigate({ to: runsPath(), search: search ?? {} })}
        onOpenChatSearch={onOpenChatSearch}
        onOpenTours={onOpenTours}
      />
    </>
  );
}
