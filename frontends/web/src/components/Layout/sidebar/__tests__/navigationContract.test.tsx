// Copyright (c) 2026 Reliant Labs

/**
 * Web's half of the navigation contract shared with native
 * (packages/app-core/test/navigation-contract.ts): with every shared label and
 * path marked, what the nav renders and links to must carry the mark.
 */

import type * as Navigation from "@reliantlabs/app-core/navigation";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { navigationViolations, type Observed } from "../../../../../../../packages/app-core/test/navigation-contract";

vi.mock("@reliantlabs/app-core/navigation", async (importOriginal) => {
  const { markNavigation } = await import("../../../../../../../packages/app-core/test/navigation-contract");
  return markNavigation(await importOriginal<typeof Navigation>());
});

// The sidebar's own data, answered empty: only its headings and rows are read.
vi.mock("../../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => "ready" }));
vi.mock("../../../Phone/PhoneNavItem", () => ({ PhoneNavItem: () => null }));
vi.mock("@/hooks/phone-queries", () => ({ usePhoneNeedsYou: () => 0 }));
vi.mock("@/hooks/project-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({ projects: [] }),
}));
vi.mock("@/hooks/chat-queries", () => ({
  useGroupChatList: () => ({ data: undefined }),
  useChatListWithWorkspaces: () => ({ data: { chats: [], lastUserUpdateSequence: 0, mainWorktrees: [] }, isLoading: false }),
  useArchivedChats: () => ({ data: [], isFetched: true }),
  usePermanentlyDeleteChat: () => ({ mutateAsync: vi.fn() }),
  useArchiveChat: () => ({ mutateAsync: vi.fn(), mutate: vi.fn() }),
  useRenameChat: () => ({ mutateAsync: vi.fn() }),
  useUnarchiveChat: () => ({ mutateAsync: vi.fn() }),
  useChat: () => ({ data: undefined }),
}));
vi.mock("@/hooks/inbox-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/inbox-queries")>()),
  useInboxCounts: () => ({ data: { blockingCount: 0, hasInformational: false }, isError: false }),
  useInboxProjectId: () => undefined,
}));
// The phone drawer's list reads its scope from the URL: answered here, so no router is needed.
vi.mock("../../../Mobile/useMobileChats", () => ({
  useMobileChats: () => ({ sections: "all", chats: [], mainWorktrees: [], pending: false, failed: false, retry: () => {}, retrying: false }),
}));
vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<typeof import("@tanstack/react-router")>()),
  useParams: () => ({}),
}));
vi.mock("@/hooks/message-queries", () => ({ useMarkUnread: () => ({ mutateAsync: vi.fn() }) }));

import * as marked from "@reliantlabs/app-core/navigation";

import { setTransport } from "@/lib/connect";
import { inboxPath } from "@/lib/paths";
import { orgFormOf } from "@/lib/paths/org";
import { mockTransport } from "@/lib/test-utils";

import { consolePageOf, orgPageOf } from "../../../Forge/Console/paths";
import { registerSecurityNav } from "../../../Forge/Security/registerSecurityNav";
import { MobileNavChatList } from "../../../Mobile/MobileNavChatList";
import { Sidebar } from "../../Sidebar";
import { childrenOf, hrefOf, hybridNav, type NavCtx, type NavItem } from "../navConfig";
import { ALL_PROJECTS_PICK, useShellLastPick } from "../shellProject";

const APP = "shopfront";

/** The nav's context with one app focused, or every project in view (the org-wide pages). */
function ctx(mode: "one" | "all"): NavCtx {
  const pathname = inboxPath();
  return {
    pathname,
    search: {},
    mode,
    projectId: "p1",
    projectName: APP,
    app: APP,
    // Any console model: without one the registered rows (Security's) are not drawn.
    console: { envs: [] } as unknown as NavCtx["console"],
    page: consolePageOf(pathname)?.page ?? null,
    orgPage: orgPageOf(pathname),
  };
}

/** Every item the config draws, by id, at any depth. */
function itemsById(context: NavCtx): Map<string, NavItem> {
  const found = new Map<string, NavItem>();
  const walk = (items: readonly NavItem[]) => {
    for (const item of items) {
      found.set(item.id, item);
      walk(childrenOf(item, context));
    }
  };
  walk([...hybridNav.items, ...hybridNav.footer]);
  return found;
}

let unregister: () => void;
beforeEach(() => {
  unregister = registerSecurityNav();
  setTransport(mockTransport({ "RunService.ListRuns": () => ({ runs: [], nextPageToken: "" }) }));
  useShellLastPick.setState({ key: ALL_PROJECTS_PICK });
});
afterEach(() => {
  cleanup();
  unregister();
  setTransport(null);
});

describe("the shared navigation definition", () => {
  it("is what web's nav shows and links to", () => {
    const observed: Observed = {};
    const read = (id: keyof Observed, itemId: string, mode: "one" | "all" = "one") => {
      const context = ctx(mode);
      const item = itemsById(context).get(itemId);
      if (!item) return;
      observed[id] = { label: "label" in item ? item.label : undefined, path: hrefOf(item, context) };
    };
    read("agents", "agents");
    read("observe", "observability");
    read("insights", "insights");
    read("runs", "workflows-runs");
    // The org-wide pages are the canonical ones: they name no app.
    read("alerts", "obs-alerts", "all");
    read("issues", "obs-errors", "all");
    read("releases", "releases");
    read("vulnerabilities", "registered-vulnerabilities");
    read("test-runs", "tests-runs");
    read("analytics", "analytics");
    read("settings", "settings");
    read("inbox", "inbox");

    // Chats, Inbox and Help are slots the sidebar fills: read what it renders.
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <Sidebar pathname="/" />
      </QueryClientProvider>,
    );
    const text = (testId: string) => screen.queryAllByTestId(testId)[0]?.textContent ?? undefined;
    const agents = itemsById(ctx("all")).get("agents")!;
    observed.chats = { label: text("sidebar-chats-heading"), path: hrefOf(agents, ctx("all")) };
    const inboxHref = screen.queryAllByTestId("sidebar-inbox-button")[0]?.getAttribute("href") ?? undefined;
    observed.inbox = { label: text("sidebar-inbox-button"), path: inboxHref };
    observed.help = { label: text("nav-help") };

    expect(navigationViolations("web", marked, observed, APP)).toEqual([]);
  });

  it("heads the phone drawer's chat list too", () => {
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <MobileNavChatList place="capped" depth={0} onOpen={() => {}} />
      </QueryClientProvider>,
    );
    expect(screen.getByTestId("mobile-nav-chat-list").textContent).toContain(marked.navigation.chats.label);
  });

  it("puts a shared destination under an org the way web does", () => {
    for (const item of Object.values(marked.navigation)) {
      if (item.path && item.id !== "settings") expect(marked.orgRelativePath(item.path)).toBe(orgFormOf(item.path));
    }
  });
});
