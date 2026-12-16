// Copyright (c) 2026 Reliant Labs

/**
 * Renders the real console over the fixture group Storefront (split world)
 * or shop alone, for the groupIsOneApp*.test.tsx files
 * (dev-docs/design/group-console.md). Each test file still declares the three
 * module mocks itself (vi.mock is hoisted per file):
 *
 *   vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
 *   vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
 *   vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));
 */

import { render } from "@testing-library/react";
import { useRouterState } from "@tanstack/react-router";
import type { ReactNode } from "react";
import type { Interceptor } from "@connectrpc/connect";

import { SHOP_SERVE } from "@/fixtures/shop";
import { GROUP_WORLD_GROUP_ID, groupWorldPack, groupWorldProjectId } from "@/fixtures/shop/groupWorld";
import { shopProject } from "@/fixtures/shop/workspace";
import type { FixturePack } from "@/fixtures/transport";
import { ShellFrameContext } from "@/components/Layout/shell/shellFrame";
import { usePublishShellScope, useShellProject } from "@/components/Layout/sidebar/shellProject";

import { ConsoleFixturePreview } from "../../__preview__/ConsoleFixturePreview";

/** One app with three services: shop alone, unsplit. A group of three apps with one service each: the split world. */
export const ONE_APP = groupWorldPack();
export const SPLIT = groupWorldPack({ split: true });
const PROJECT = { ...shopProject(), id: groupWorldProjectId("shop") };

/**
 * The shell's scope from the URL, published as the app's shell does (Layout/sidebar/shellProject.ts), and
 * the console's URL (its memory history) for a test to read: harnessUrl().
 */
function ScopeFrame({ children }: { children: ReactNode }) {
  const { pathname, search, href } = useRouterState({ select: (state) => ({ pathname: state.location.pathname, search: state.location.search as Record<string, unknown>, href: state.location.href }) });
  const shell = useShellProject(pathname, search);
  usePublishShellScope(shell, search);
  return (
    <>
      <output hidden data-testid="harness-url">
        {href}
      </output>
      {children}
    </>
  );
}

/** The console's current URL as a URL (its query in `searchParams`). */
export function harnessUrl(): URL {
  return new URL(document.querySelector('[data-testid="harness-url"]')?.textContent ?? "/", "http://harness.invalid");
}

/** Test ids only the rejected blended pages drew (reliant#4553). None may appear. */
const GROUP_ONLY = /^(blend-|project-filter|app-tag-|several-section|several-project-sections|services-silent|services-none-shown)/;

export function groupOnlyIds(root: HTMLElement): string[] {
  return [...root.querySelectorAll("[data-testid]")].map((el) => el.getAttribute("data-testid")!).filter((id) => GROUP_ONLY.test(id));
}

/**
 * The console at `page` (a path under the app, "" for its Overview, or a full
 * path starting with "/" such as "/forge/ml/runs"), with the shell showing the
 * group or shop alone. `search` adds to the query; `pack` serves another
 * world (groupWorldPack's GroupWorldOptions), `interceptors` watch the calls
 * (recordRequests). The group reads the split
 * world (each app its own workloads) unless `world: "full"`, where every app
 * runs api/inventory/worker (name collisions).
 */
export function openConsole(
  page: string,
  scope: "group" | "one",
  {
    env = "prod",
    search = "",
    world = "split",
    pack,
    interceptors,
    inShell = false,
  }: {
    env?: string;
    search?: string;
    world?: "split" | "full";
    pack?: FixturePack;
    interceptors?: Interceptor[];
    /** Render the console as a page of the app's shell (its landing layouts: the Overview's Services strip). */
    inShell?: boolean;
  } = {},
) {
  const shellScope = scope === "group" ? `group=${GROUP_WORLD_GROUP_ID}` : `projects=${groupWorldProjectId("shop")}`;
  const base = page.startsWith("/") ? page : `/forge/p/shop${page ? `/${page}` : ""}`;
  const path = `${base}${base.includes("?") ? "&" : "?"}${shellScope}&env=${env}${search ? `&${search}` : ""}`;
  const serve = interceptors ? { ...SHOP_SERVE, interceptors } : SHOP_SERVE;
  return render(<ConsoleFixturePreview path={path} pack={pack ?? (scope === "group" && world === "split" ? SPLIT : ONE_APP)} serve={serve} project={PROJECT} frame={ScopeFrame} wrap={inShell ? inTheShell : undefined} />);
}

const IN_SHELL = { inShell: true, navDocked: true };
const inTheShell = (console: ReactNode) => <ShellFrameContext.Provider value={IN_SHELL}>{console}</ShellFrameContext.Provider>;

/** What a request names, as text (its method and JSON body): what `recordRequests` keeps. */
export interface RecordedRequest {
  method: string;
  body: string;
}

/** An interceptor that records every request the console makes (pass it as openConsole's `interceptors`). */
export function recordRequests(): { interceptor: Interceptor; requests: RecordedRequest[] } {
  const requests: RecordedRequest[] = [];
  const interceptor: Interceptor = (next) => async (req) => {
    const body = req.stream ? "(stream)" : JSON.stringify(req.message, (key, value: unknown) => (key === "$typeName" ? undefined : typeof value === "bigint" ? String(value) : value));
    requests.push({ method: `${req.method.parent.typeName}/${req.method.name}`, body });
    return next(req);
  };
  return { interceptor, requests };
}

/** jsdom lays nothing out: the pages' charts measure themselves. Call in beforeAll. */
export function stubResizeObserver() {
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as never;
}
