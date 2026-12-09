// Copyright (c) 2026 Reliant Labs

import type { ReactNode } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import { RunbookKind, RunbookTrust } from "@/gen/controlplane/services/runbooks/v1/runbooks_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

import { runbooksRetry, useResolvedRunbooks, useRunbookIndex, useRunbookReviewAccess } from "../runbook-queries";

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
