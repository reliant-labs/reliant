// Copyright (c) 2026 Reliant Labs

import { QueryClient } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { createForgeConsoleRoutes, type ForgeConsoleComponents } from "@/forgeConsoleRoutes";
import { ActivityActorKind, ActivityService, type ListActivityRequest } from "@/gen/controlplane/services/activity/v1/activity_pb";
import { mockTransport } from "@/lib/test-utils";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { forgeConsoleActivitySearchSchema } from "@/routeSchemas";

import { ActivityFeed } from "../ActivityFeed";
import { useActivitySearch } from "../ActivityFilterBar";
import { activityFilters, type ActivitySearch } from "../activityUrl-model";

const FILTERS: ActivitySearch = { q: "refund", actor: "123", actorKind: "machine", verb: ["promote"], kind: ["release"], target: "v1", via: "ci", period: "7d" };
const PATH = "/forge/p/shop/activity";
const scope = { orgId: "org", projectId: "shop", envIds: ["prod"] };

function ActivityPage() {
  const { search, onSearch, onFilter } = useActivitySearch();
  const filters = activityFilters(search);
  return <>
    <button onClick={() => onSearch(FILTERS)}>Apply filters</button>
    <ActivityFeed scope={scope} filters={filters} onFilter={onFilter} subject="activity" empty="No activity" />
  </>;
}

function renderActivity(url = `${PATH}?env=prod`) {
  const requests: ListActivityRequest[] = [];
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const transportScope = createTransportScope({
    id: "activity-router-test",
    queryClient,
    transport: mockTransport({
      [`${ActivityService.typeName}/${ActivityService.method.listActivity.name}`]: (req) => {
        requests.push(req as ListActivityRequest);
        return { events: [{ id: "event", actor: { id: "123", kind: ActivityActorKind.MACHINE }, verb: "promote", target: { kind: "release", id: "v2" }, via: "ci" }] };
      },
    }),
  });
  const root = createRootRoute({ component: Outlet });
  const components = new Proxy({}, { get: (_, key) => key === "activity" ? ActivityPage : Outlet }) as ForgeConsoleComponents;
  const tree = createForgeConsoleRoutes(() => root, components);
  const router = createRouter({ routeTree: root.addChildren([tree]), history: createMemoryHistory({ initialEntries: [url] }) });
  render(<TransportScopeProvider scope={transportScope}><RouterProvider router={router} /></TransportScopeProvider>);
  return { router, requests, dispose: () => { cleanup(); queryClient.clear(); } };
}

afterEach(cleanup);

const expectedFilters = {
  query: "refund", actorId: "123", actorKind: ActivityActorKind.MACHINE, verb: "promote", verbs: ["promote"], targetKind: "release", targetKinds: ["release"], targetId: "v1", via: "ci",
};

async function expectFilteredRequest(requests: ListActivityRequest[]) {
  await waitFor(() => expect(requests.at(-1)).toMatchObject(expectedFilters));
  expect(requests.at(-1)?.scope?.timeRange?.relative?.last?.seconds).toBe(604800n);
}

describe("Activity's real console route", () => {
  it("keeps every filter through navigation, object clicks and reopening a shared link", async () => {
    const first = renderActivity();
    fireEvent.click(await screen.findByRole("button", { name: "Apply filters" }));
    await expectFilteredRequest(first.requests);
    expect(first.router.state.matches.at(-1)?.search).toMatchObject({ env: "prod", ...FILTERS });

    const shared = first.router.state.location.href;
    fireEvent.click(await screen.findByTestId("activity-filter-target"));
    await waitFor(() => expect(first.requests.at(-1)).toMatchObject({ ...expectedFilters, targetId: "v2", targetKind: "release" }));
    first.dispose();

    const reopened = renderActivity(shared);
    await expectFilteredRequest(reopened.requests);
    reopened.dispose();
  });

  it("sends both custom time bounds from a shared link", async () => {
    const from = "2026-11-18T10:00:00Z";
    const to = "2026-11-19T10:00:00Z";
    const page = renderActivity(`${PATH}?${new URLSearchParams({ env: "prod", q: "refund", actor: "123", actorKind: "machine", verb: "promote", kind: "release", target: "v1", via: "ci", from, to })}`);
    await waitFor(() => expect(page.requests.at(-1)).toMatchObject(expectedFilters));
    expect(page.requests.at(-1)?.scope?.timeRange).toMatchObject({
      start: { seconds: BigInt(Date.parse(from) / 1000) },
      end: { seconds: BigInt(Date.parse(to) / 1000) },
    });
    page.dispose();
  });

  it("validates filter values with the URL model instead of passing invalid values through", () => {
    expect(forgeConsoleActivitySearchSchema.parse({ env: "prod", actor: 123, actorKind: "robot", verb: "x".repeat(65), kind: [], target: true, via: "x".repeat(33), period: "year", from: "bad", to: "bad" })).toEqual({ env: "prod", actor: "123" });
    expect(forgeConsoleActivitySearchSchema.parse({ period: "7d", from: "2026-11-18", to: "2026-11-19" })).toEqual({ period: "7d" });
    expect(forgeConsoleActivitySearchSchema.parse({ q: "  refund ", verb: ["promote", "rollback"], kind: "release" })).toEqual({ q: "refund", verb: ["promote", "rollback"], kind: ["release"] });
    expect(forgeConsoleActivitySearchSchema.parse({ from: "2026-11-19", to: "2026-11-18" })).toEqual({});
  });
});
