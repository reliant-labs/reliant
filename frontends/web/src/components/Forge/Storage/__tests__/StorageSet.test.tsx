// Copyright (c) 2026 Reliant Labs

/**
 * The storage browser over a SET of apps (hooks/appSet.tsx): a set's
 * environment lists every member environment's buckets as one list, a name
 * two members use shown `app/name`, and a bucket is read in its own member
 * environment by its own name. The set's synthetic environment id is never
 * sent.
 */

import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";

import { AppSetProvider, mergedEnvId, mergeLiveEnvs, type AppSetValue } from "@/hooks/appSet";
import { memberEnvItems } from "@/hooks/memberEnvLists";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import type { LiveEnv } from "@/services/forge/live";

import { setReaderPrincipal } from "../../AuditedAccess/readerSession";
import { createStorageFixture, storageFixtureTransport } from "../__fixtures__/fixtureStorageService";
import { StorageBrowser } from "../StorageBrowser";
import type { StorageSearch } from "../storageUrl-model";
import { callsOf, storageHref } from "./storageTestUtils";

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
}));

beforeEach(() => setReaderPrincipal("fixture-reader", true));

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

function renderInSet(set: AppSetValue, api = createStorageFixture()) {
  let current: StorageSearch = {};
  function Harness() {
    const [search, setSearch] = useState<StorageSearch>({});
    current = search;
    return <StorageBrowser env={{ id: mergedEnvId("staging"), name: "staging" }} search={search} onNavigate={(next) => setSearch(next)} href={storageHref} onDownloadUrl={() => undefined} />;
  }
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const scope = createTransportScope({ id: "storage-set-fixture", transport: storageFixtureTransport(api), queryClient: client });
  render(
    <TransportScopeProvider scope={scope}>
      <AppSetProvider value={set}>
        <Harness />
      </AppSetProvider>
    </TransportScopeProvider>
  );
  return { api, search: () => current };
}

describe("a set's environment", () => {
  it("lists every member environment's buckets, names two members share as app/name, and reads one in its own environment", async () => {
    const set = setOf([
      { app: "shop", envs: [env("shop", "staging")] },
      { app: "blog", envs: [env("blog", "staging")] },
    ]);
    const view = renderInSet(set);
    // Both members declare the fixture's buckets: every name is shared, so each is qualified.
    // The default is the first listed, as for one app: the first member's first bucket.
    await waitFor(() => expect(view.search().bucket).toBe("shop/exports"));
    const buckets = screen.getByTestId("storage-buckets");
    for (const name of ["blog/exports", "blog/uploads", "shop/exports", "shop/uploads"]) expect(within(buckets).getByTestId(`storage-bucket-${name}`)).toBeInTheDocument();
    await screen.findByTestId("storage-table");
    expect(callsOf(view.api, "listBrowsableBuckets").map((call) => call.environmentId).sort()).toEqual(["blog-staging", "shop-staging"]);
    expect(callsOf(view.api, "listObjects").every((call) => call.environmentId === "shop-staging" && call.bucket === "exports")).toBe(true);
    expect(view.api.calls.some((call) => JSON.stringify(call.req).includes("appset:"))).toBe(false);
  });
});

describe("memberEnvItems", () => {
  it("qualifies only the names two members use", () => {
    const set = setOf([
      { app: "shop", envs: [env("shop", "prod")] },
      { app: "blog", envs: [env("blog", "prod")] },
    ]);
    const items = memberEnvItems(
      set,
      [
        { environmentId: "shop-prod", items: ["main", "assets"] },
        { environmentId: "blog-prod", items: ["main", "posts"] },
      ],
      (name) => name
    );
    expect(items.map((item) => [item.shown, item.environmentId, item.name])).toEqual([
      ["shop/main", "shop-prod", "main"],
      ["assets", "shop-prod", "assets"],
      ["blog/main", "blog-prod", "main"],
      ["posts", "blog-prod", "posts"],
    ]);
    // Outside a set: as is.
    expect(memberEnvItems(null, [{ environmentId: "e", items: ["main"] }], (name) => name)[0]!.shown).toBe("main");
  });
});
