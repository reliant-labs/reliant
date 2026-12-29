// Copyright (c) 2026 Reliant Labs

/**
 * The brand at the top of the one shell (REL-46, owner's option A): drawn
 * exactly once. The macOS app, windowed, has a strip beside its window
 * buttons and the mark and the name go there; everywhere else (Windows,
 * Linux, the browser, a Mac in full screen) the mark alone stands before the
 * org. With no org the row's org half is the mark, and the strip stays empty.
 * Collapsed, the nav is off screen and inert, and the page header draws its
 * own mark (Header.topBar.test.tsx).
 */

import { act, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { renderWithSession } from "@/lib/test-utils";
import { useWorkspaceStateStore } from "@/store/workspaceStateStore";

const probe = vi.hoisted(() => ({
  org: null as { id: string; name: string } | null,
  fullscreen: false,
  onFullscreen: null as ((fullscreen: boolean) => void) | null,
}));

vi.mock("@/hooks/useNarrowViewport", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/useNarrowViewport")>()),
  useNarrowViewport: () => false,
}));
vi.mock("@/hooks/useOrgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/useOrgs")>()),
  useActiveOrg: () => ({
    orgs: probe.org ? [probe.org] : [],
    active: probe.org,
    activeOrgId: probe.org?.id ?? null,
    defaultOrgId: probe.org?.id ?? "",
    canSwitch: false,
    select: vi.fn(),
  }),
}));

import { ShellScopeHeaderRow } from "../../sidebar/ProjectSwitcher";
import type { ShellProject } from "../../sidebar/shellProject";
import { AppShellFrame, type ShellNavProps } from "../AppShell";
import { toggleShellNav } from "../shellFrame";

const SHELL: ShellProject = {
  mode: "one",
  ids: ["p1"],
  key: "p1",
  name: "shop",
  projectId: "p1",
  app: null,
  deployed: false,
  row: undefined,
  catalog: undefined,
  lens: null,
  lensName: null,
  lensGroup: null,
  lensIds: [],
  lensReady: true,
};

/** The app's nav, cut to its top bar: the row the brand shares with the strip. */
function BrandNav({ pathname }: ShellNavProps) {
  return <ShellScopeHeaderRow shell={SHELL} pathname={pathname} />;
}

function renderShell() {
  const root = createRootRoute({
    component: () => (
      <AppShellFrame nav={BrandNav}>
        <Outlet />
      </AppShellFrame>
    ),
  });
  const app = createRoute({ getParentRoute: () => root, id: "_app", component: () => <Outlet /> });
  const home = createRoute({ getParentRoute: () => app, path: "/", component: () => <div data-testid="page">chats</div> });
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([home])]),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  renderWithSession(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
}

type Platform = "darwin" | "win32" | "linux" | "browser";

function onPlatform(platform: Platform, nativeTitleBar = false) {
  if (platform === "browser") {
    delete (window as { electronAPI?: unknown }).electronAPI;
    return;
  }
  (window as { electronAPI?: unknown }).electronAPI = {
    platform,
    nativeTitleBar,
    getFullscreenStatus: async () => probe.fullscreen,
    onFullscreenChanged: (callback: (fullscreen: boolean) => void) => {
      probe.onFullscreen = callback;
      return () => {
        probe.onFullscreen = null;
      };
    },
  };
}

/** Every brand the shell draws, by where it is. */
function brands(): string[] {
  return Array.from(document.querySelectorAll("[data-testid=shell-title-brand], [data-testid=shell-scope-brand], [data-testid=org-header-brand]")).map(
    (el) => el.getAttribute("data-testid")!,
  );
}

/** The brand as assistive technology meets it: its name, once, and never a stop in keyboard order. */
function expectNamedOnce(where: "strip" | "row") {
  const nav = screen.getByTestId("shell-nav");
  const images = within(nav).queryAllByRole("img", { name: "Reliant" });
  const names = within(nav).queryAllByText("Reliant");
  if (where === "strip") {
    expect(images).toHaveLength(0);
    expect(names).toHaveLength(1);
  } else {
    expect(images).toHaveLength(1);
    expect(names).toHaveLength(0);
    expect(images[0]).not.toHaveAttribute("tabindex");
  }
  expect(within(nav).queryByRole("link", { name: /reliant/i })).toBeNull();
}

function setWidths(outer: number, inner: number) {
  Object.defineProperty(window, "outerWidth", { configurable: true, value: outer });
  Object.defineProperty(window, "innerWidth", { configurable: true, value: inner });
}

beforeEach(() => {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  probe.org = { id: "org-a", name: "Acme" };
  probe.fullscreen = false;
  probe.onFullscreen = null;
  setWidths(1400, 1400);
  useWorkspaceStateStore.getState().setLeftSidebarExpandedGlobal(true);
});

afterEach(() => {
  delete (window as { electronAPI?: unknown }).electronAPI;
  vi.unstubAllGlobals();
});

describe("the shell's brand", () => {
  it("on a Mac, windowed: the mark and the name in the strip beside the window buttons, none in the row", async () => {
    onPlatform("darwin");
    renderShell();
    const strip = await screen.findByTestId("shell-title-strip");
    expect(within(strip).getByTestId("shell-title-brand")).toHaveTextContent("Reliant");
    // The strip still holds the way to hide the nav, after the brand.
    expect(within(strip).getByRole("button", { name: "Hide sidebar" })).toBeInTheDocument();
    expect(brands()).toEqual(["shell-title-brand"]);
    expectNamedOnce("strip");
  });

  it("keeps the sidebar toggle but leaves dragging and window buttons to the native title bar", async () => {
    onPlatform("darwin", true);
    renderShell();
    const strip = await screen.findByTestId("shell-title-strip");
    expect(within(strip).getByRole("button", { name: "Hide sidebar" })).toBeInTheDocument();
    expect(strip.style.paddingLeft).toBe("12px");
    expect(strip.style.getPropertyValue("-webkit-app-region")).toBe("");
    expect((strip.style as unknown as { WebkitAppRegion?: string }).WebkitAppRegion).toBeUndefined();
  });

  it("on a Mac in full screen, where the strip goes away: the mark alone before the org", async () => {
    probe.fullscreen = true;
    onPlatform("darwin");
    renderShell();
    await waitFor(() => expect(screen.queryByTestId("shell-title-strip")).toBeNull());
    expect(brands()).toEqual(["shell-scope-brand"]);
    expectNamedOnce("row");
  });

  it("moves between the strip and the row in one render as the window enters and leaves full screen", async () => {
    onPlatform("darwin");
    renderShell();
    await screen.findByTestId("shell-title-brand");
    await waitFor(() => expect(probe.onFullscreen).not.toBeNull());

    act(() => probe.onFullscreen!(true));
    expect(brands()).toEqual(["shell-scope-brand"]);
    act(() => probe.onFullscreen!(false));
    expect(brands()).toEqual(["shell-title-brand"]);
  });

  it.each(["win32", "linux", "browser"] as const)("on %s, with no strip: the mark alone before the org", async (platform) => {
    onPlatform(platform);
    renderShell();
    const row = await screen.findByTestId("shell-scope-header");
    expect(screen.queryByTestId("shell-title-strip")).toBeNull();
    // First in the row, before the org switcher.
    expect(row.firstElementChild).toHaveAttribute("data-testid", "shell-scope-brand");
    expect(brands()).toEqual(["shell-scope-brand"]);
    expectNamedOnce("row");
  });

  it.each(["darwin", "win32", "browser"] as const)("with no org on %s: the row's mark stands in for the org, and nothing more", async (platform) => {
    probe.org = null;
    onPlatform(platform);
    renderShell();
    await screen.findByTestId("org-header-brand");
    expect(brands()).toEqual(["org-header-brand"]);
    if (platform === "darwin") expect(screen.getByTestId("shell-title-strip")).not.toHaveTextContent("Reliant");
    expectNamedOnce("row");
  });

  it.each(["darwin", "browser"] as const)("collapsed on %s: the nav's brand is off screen and inert, leaving the page header's", async (platform) => {
    onPlatform(platform);
    renderShell();
    await screen.findByTestId("shell-nav");
    act(() => toggleShellNav());
    const nav = screen.getByTestId("shell-nav");
    expect(nav).toHaveAttribute("inert");
    for (const id of brands()) expect(nav).toContainElement(screen.getByTestId(id));
  });

  it("keeps clear of the window buttons at any zoom: they do not zoom, so the strip's inset divides by it", async () => {
    onPlatform("darwin");
    renderShell();
    const strip = await screen.findByTestId("shell-title-strip");
    expect(strip.style.paddingLeft).toBe("80px");

    act(() => {
      setWidths(1400, 700); // 200%
      window.dispatchEvent(new Event("resize"));
    });
    expect(strip.style.paddingLeft).toBe("40px");

    act(() => {
      setWidths(700, 1400); // 50%
      window.dispatchEvent(new Event("resize"));
    });
    expect(strip.style.paddingLeft).toBe("160px");
  });
});
