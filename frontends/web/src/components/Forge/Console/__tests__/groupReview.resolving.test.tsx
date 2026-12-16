// Copyright (c) 2026 Reliant Labs

/**
 * A LIST PAGE OPENED ON SEVERAL PROJECTS NEVER WAITS FOREVER for the shell's
 * scope (Console/consoleAppSet.tsx useSetResolving). The page waits for the
 * nav to publish the URL's scope so it reads nothing for the URL's app alone;
 * a host with no publisher (no shell, an embed, a preview whose nav publishes
 * nothing) reads as it can instead, and a scope published later still makes
 * it the set.
 *
 * The group Storefront's Releases page (groupHarness.tsx's split world):
 * over the group every app's v1.8.3 is shown `app/v1.8.3`; shop alone shows
 * a bare v1.8.3.
 */

import { render, screen, waitFor } from "@testing-library/react";
import { useRouterState } from "@tanstack/react-router";
import type { Interceptor } from "@connectrpc/connect";
import { useEffect, useState, type ComponentType, type ReactNode } from "react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";

import { SHOP_SERVE } from "@/fixtures/shop";
import { GROUP_WORLD_GROUP_ID, groupWorldProjectId } from "@/fixtures/shop/groupWorld";
import { shopProject } from "@/fixtures/shop/workspace";
import { usePublishShellScope, useShellProject } from "@/components/Layout/sidebar/shellProject";

import { ConsoleFixturePreview } from "../../__preview__/ConsoleFixturePreview";
import { SCOPE_WAIT_CAP_MS } from "../consoleAppSet";
import { SPLIT, stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "https://cp.test.invalid",
}));
vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG,
}));

const WAIT = { timeout: 30_000 };
const PROJECT = { ...shopProject(), id: groupWorldProjectId("shop") };
const PATH = `/forge/p/shop/releases?group=${GROUP_WORLD_GROUP_ID}&env=prod`;

/** Every call the transport answered: `Service/Method` and its request. */
let calls: { method: string; message: Record<string, unknown> }[] = [];
const counting: Interceptor = (next) => (req) => {
  calls.push({ method: `${req.method.parent.name}/${req.method.name}`, message: (req.stream ? {} : req.message) as unknown as Record<string, unknown> });
  return next(req);
};
const SERVE = { ...SHOP_SERVE, interceptors: [counting] };

/** The shell's scope from the URL, published as the app's nav does (groupHarness.tsx's ScopeFrame). */
function Publisher() {
  const { pathname, search } = useRouterState({ select: (state) => ({ pathname: state.location.pathname, search: state.location.search as Record<string, unknown> }) });
  usePublishShellScope(useShellProject(pathname, search), search);
  return null;
}

/** A host that publishes the scope with the page: the normal shell. */
function PublishingFrame({ children }: { children: ReactNode }) {
  return (
    <>
      <Publisher />
      {children}
    </>
  );
}

/** A host with no shell and nothing that publishes: an embed. */
function BareFrame({ children }: { children: ReactNode }) {
  return <>{children}</>;
}

/** A publisher that mounts well after the wait for one: the scope is published late. */
const LATE_MS = 1_500;
function LateFrame({ children }: { children: ReactNode }) {
  const [late, setLate] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => setLate(true), LATE_MS);
    return () => clearTimeout(timer);
  }, []);
  return (
    <>
      {late && <Publisher />}
      {children}
    </>
  );
}

/**
 * The console at PATH in `frame` (the preview's own shell frame when none:
 * a shell whose nav publishes nothing). `waited()` is how long the page
 * showed the resolving state, from its first frame to its last.
 */
function open(frame?: ComponentType<{ children: ReactNode }>) {
  calls = [];
  let shownAt: number | null = null;
  let goneAt: number | null = null;
  const observer = new MutationObserver(() => {
    const shown = !!document.querySelector('[data-testid="console-set-resolving"]');
    if (shown && shownAt === null) shownAt = performance.now();
    if (!shown && shownAt !== null && goneAt === null) goneAt = performance.now();
  });
  observer.observe(document.body, { childList: true, subtree: true });
  const view = render(<ConsoleFixturePreview path={PATH} pack={SPLIT} serve={SERVE} project={PROJECT} {...(frame ? { frame } : {})} />);
  return {
    view,
    waited: () => (shownAt === null ? 0 : (goneAt ?? performance.now()) - shownAt),
    stop: () => observer.disconnect(),
  };
}

const onePageReleaseReads = () => calls.filter((call) => call.method === "DeployService/ListReleases" && typeof call.message.project === "string" && call.message.project !== "").length;

describe("a list page over several projects never waits forever for the shell's scope", () => {
  beforeAll(stubResizeObserver);
  afterEach(() => {
    calls = [];
  });

  it("(a) no shell and no publisher: the page renders, read as the URL's app", async () => {
    const page = open(BareFrame);
    await screen.findByTestId("console-releases", {}, WAIT);
    expect(screen.queryByTestId("console-set-resolving")).toBeNull();
    // Nothing will publish: the page does not wait for the cap.
    expect(page.waited()).toBeLessThan(SCOPE_WAIT_CAP_MS);
    await waitFor(() => expect(screen.getAllByText("v1.8.3").length).toBeGreaterThan(0), WAIT);
    page.stop();
    page.view.unmount();
  }, 90_000);

  it("(a) a shell frame whose nav publishes nothing: the page renders once no publisher has mounted", async () => {
    const page = open();
    await screen.findByTestId("console-releases", {}, WAIT);
    expect(screen.queryByTestId("console-set-resolving")).toBeNull();
    expect(page.waited()).toBeLessThan(SCOPE_WAIT_CAP_MS);
    page.stop();
    page.view.unmount();
  }, 90_000);

  it("(b) a scope published late still makes the page the set", async () => {
    const page = open(LateFrame);
    await screen.findByTestId("console-releases", {}, WAIT);
    // Every member's v1.8.3, named by its app: the group, not shop alone.
    await waitFor(
      () => {
        for (const app of ["shop", "billing", "search"]) expect(screen.getAllByText(`${app}/v1.8.3`).length).toBeGreaterThan(0);
      },
      WAIT,
    );
    expect(screen.queryByTestId("console-set-resolving")).toBeNull();
    page.stop();
    page.view.unmount();
  }, 90_000);

  it("(c) with the shell publishing, nothing is read for the URL's app alone", async () => {
    const page = open(PublishingFrame);
    await screen.findByTestId("console-releases", {}, WAIT);
    await waitFor(() => expect(screen.getAllByText("billing/v1.8.3").length).toBeGreaterThan(0), WAIT);
    // The set's one ListReleases (ListReleases.projects), never one naming the URL's app.
    expect(calls.filter((call) => call.method === "DeployService/ListReleases").length).toBeGreaterThan(0);
    expect(onePageReleaseReads()).toBe(0);
    page.stop();
    page.view.unmount();
  }, 90_000);
});
