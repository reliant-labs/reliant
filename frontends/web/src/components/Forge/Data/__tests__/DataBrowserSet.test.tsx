// Copyright (c) 2026 Reliant Labs

/**
 * The data browser over a SET of apps (hooks/appSet.tsx): a set's environment
 * lists every member environment's databases as one list, a name two members
 * use shown `app/name`, and the chosen database is described in its own
 * member environment by its own name. The set's synthetic id is never sent.
 */

import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";

import { AppSetProvider, mergedEnvId, mergeLiveEnvs, type AppSetValue } from "@/hooks/appSet";
import type { LiveEnv } from "@/services/forge/live";

import { createDataFixtureApi } from "../__fixtures__/fixtureDataApi";
import { DataBrowser } from "../DataBrowser";
import type { DataSearch } from "../dataUrl-model";
import { dataFixtureWrapper, dataHref } from "./dataTestUtils";

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
}));

const env = (project: string, name: string): LiveEnv => ({ id: `${project}-${name}`, name, project, kind: "persistent", holds: [] }) as unknown as LiveEnv;

function setOf(byApp: { app: string; envs: LiveEnv[] }[]): AppSetValue {
  const naming = { workloads: new Map(), versions: new Map() };
  const merged = mergeLiveEnvs("shop", byApp, naming);
  return {
    focus: "shop",
    members: byApp.map(({ app }) => ({ app, name: app, key: `p-${app}`, projectId: `p-${app}` })),
    beyondCap: 0,
    appOfEnv: merged.appOfEnv,
    membersOfEnv: merged.membersOfEnv,
    liveView: {} as never,
    naming,
  };
}

describe("a set's environment", () => {
  it("lists every member environment's databases, and describes the chosen one in its own environment by its own name", async () => {
    const set = setOf([
      { app: "shop", envs: [env("shop", "staging")] },
      { app: "blog", envs: [env("blog", "staging")] },
    ]);
    const api = createDataFixtureApi({ onlyShop: true });
    let current: DataSearch = {};
    function Harness() {
      const [search, setSearch] = useState<DataSearch>({});
      current = search;
      return <DataBrowser env={{ id: mergedEnvId("staging"), name: "staging" }} search={search} onNavigate={(next) => setSearch(next)} href={dataHref} />;
    }
    render(
      <AppSetProvider value={set}>
        <Harness />
      </AppSetProvider>,
      { wrapper: dataFixtureWrapper(api) }
    );
    // Both members have a database named `shop`: each is shown qualified.
    await waitFor(() => expect(current.db).toBe("shop/shop"));
    expect(screen.getByTestId("data-db-blog/shop")).toBeInTheDocument();
    await waitFor(() => expect(api.calls.some((call) => call.method === "describeDatabase")).toBe(true));
    const lists = api.calls.filter((call) => call.method === "listBrowsableDatabases").map((call) => (call.req as { environmentId: string }).environmentId);
    expect([...new Set(lists)].sort()).toEqual(["blog-staging", "shop-staging"]);
    const described = api.calls.filter((call) => call.method === "describeDatabase").map((call) => call.req as { environmentId: string; database: string });
    expect(described.every((req) => req.environmentId === "shop-staging" && req.database === "shop")).toBe(true);
    expect(api.calls.some((call) => JSON.stringify(call.req).includes("appset:"))).toBe(false);
  });
});
