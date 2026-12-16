// Copyright (c) 2026 Reliant Labs

import type { ReactNode } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import { RunbookKind, RunbookTrust } from "@/gen/controlplane/services/runbooks/v1/runbooks_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

import { AppSetProvider, NO_NAMING, type AppSetValue } from "../appSet";
import { runbookApp, runbookLabel, runbooksRetry, useResolvedRunbooks, useRunbookIndex, useRunbookReviewAccess } from "../runbook-queries";

let client: QueryClient;
function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}
function setup(handlers: Parameters<typeof mockTransport>[0]) {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  setTransport(mockTransport(handlers));
}

afterEach(() => {
  cleanup();
  client?.clear();
});

const SCOPE = { orgId: "org-1", projectId: "shop" };

describe("runbook reads", () => {
  it("map the index into the console's model", async () => {
    setup({ "RunbooksService.ListPages": { response: { pages: [{ name: "alerts/error-rate", kind: RunbookKind.ALERT, revision: { number: 3, trust: RunbookTrust.REVIEWED } }] } } });
    const { result } = renderHook(() => useRunbookIndex(SCOPE, { kind: "alert" }), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data?.pages[0]).toMatchObject({ name: "alerts/error-rate", kind: "alert", revision: { number: 3, trust: "reviewed" } });
  });

  it("wait for the org, and never resolve without a key", () => {
    setup({});
    const index = renderHook(() => useRunbookIndex({ orgId: null, projectId: "shop" }, {}), { wrapper });
    expect(index.result.current.fetchStatus).toBe("idle");
    const resolved = renderHook(() => useResolvedRunbooks(SCOPE, { env: "prod" }), { wrapper });
    expect(resolved.result.current.fetchStatus).toBe("idle");
  });

  it("retry neither a missing page nor a missing service", () => {
    expect(runbooksRetry(0, new ConnectError("gone", Code.NotFound))).toBe(false);
    expect(runbooksRetry(0, new ConnectError("no service", Code.Unimplemented))).toBe(false);
    expect(runbooksRetry(0, new ConnectError("blip", Code.Unavailable))).toBe(true);
  });
});

describe("useRunbookIndex over a set of apps", () => {
  const SET: AppSetValue = {
    focus: "shop",
    members: [
      { app: "shop", name: "shop", key: "p-shop", projectId: "p-shop" },
      { app: "billing", name: "billing", key: "p-billing", projectId: "p-billing" },
    ],
    beyondCap: 0,
    appOfEnv: new Map(),
    membersOfEnv: new Map(),
    liveView: {} as AppSetValue["liveView"],
    naming: NO_NAMING,
  };
  function setWrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>
        <AppSetProvider value={SET}>{children}</AppSetProvider>
      </QueryClientProvider>
    );
  }
  /** Each member's pages by name, one a page (a server paging hard): billing has more pages than any read cap. */
  const NAMES: Record<string, string[]> = {
    shop: ["dependencies/postgres", "services/api"],
    billing: ["dependencies/postgres", ...Array.from({ length: 14 }, (_, i) => `services/b${String(i).padStart(2, "0")}`)],
  };

  it("reads every member's whole index, merged by name, a shared name by its app, with no more to load", async () => {
    setup({
      "RunbooksService.ListPages": (req: unknown) => {
        const r = req as { projectId: string; pageToken?: string };
        const names = NAMES[r.projectId] ?? [];
        const at = Number(r.pageToken || 0);
        return { pages: names.slice(at, at + 1).map((name) => ({ name, kind: RunbookKind.SERVICE })), nextPageToken: at + 1 < names.length ? String(at + 1) : "" };
      },
    });
    const { result } = renderHook(() => useRunbookIndex(SCOPE, {}), { wrapper: setWrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    const pages = result.current.data?.pages ?? [];
    expect(pages).toHaveLength(NAMES.shop!.length + NAMES.billing!.length);
    expect(pages.map((page) => page.name)).toEqual([...NAMES.shop!, ...NAMES.billing!].sort());
    expect(pages.filter((page) => page.name === "dependencies/postgres").map(runbookLabel).sort()).toEqual(["billing/dependencies/postgres", "shop/dependencies/postgres"]);
    expect(runbookApp(pages.find((page) => page.name === "services/b13")!)).toBe("billing");
    expect(result.current.hasNextPage).toBe(false);
  });
});

describe("useRunbookReviewAccess", () => {
  it("is yes or no from the reader's own grantable set", async () => {
    setup({ "AccessTokenService.ListOrgMemberGrants": { response: { grantable: ["obs:read", "runbooks:review"] } } });
    const yes = renderHook(() => useRunbookReviewAccess("org-1"), { wrapper });
    await waitFor(() => expect(yes.result.current).toBe("yes"));
    setup({ "AccessTokenService.ListOrgMemberGrants": { response: { grantable: ["obs:read"] } } });
    const no = renderHook(() => useRunbookReviewAccess("org-1"), { wrapper });
    await waitFor(() => expect(no.result.current).toBe("no"));
  });

  it("is unknown when the reader may not list permissions: the server decides", async () => {
    setup({ "AccessTokenService.ListOrgMemberGrants": { error: new ConnectError("needs token:read", Code.PermissionDenied) } });
    const { result } = renderHook(() => useRunbookReviewAccess("org-1"), { wrapper });
    await waitFor(() => expect(client.getQueryCache().getAll()[0]?.state.status).toBe("error"));
    expect(result.current).toBe("unknown");
  });
});
