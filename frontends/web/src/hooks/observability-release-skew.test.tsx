// Copyright (c) 2026 Reliant Labs

import type { ReactNode } from "react";
import { act, cleanup, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { createFixtureApi } from "@/components/Forge/Observability/__fixtures__/fixtureApi";
import { ObservabilityFixtures } from "@/test/observabilityFixtures";
import { useReleaseSkew } from "./observability-queries";
import { observabilityServiceKeys } from "./controlplane/observability-service-hooks_gen";
import { releaseSkewRequest, type ReleaseSkew } from "@/services/controlPlane/observability/releaseSkewApi";

let client: QueryClient;
const getReleaseSkew = vi.fn();
const response: ReleaseSkew = {
  envId: "env", envName: "prod", liveRelease: "v1", liveSinceMs: null,
  clients: [], backends: [], requests: 0, unattributedRequests: 0, mismatchRate: 0, truncated: false,
};

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(1_800_000_000_000);
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  getReleaseSkew.mockReset().mockResolvedValue(response);
});
afterEach(() => {
  cleanup();
  client.clear();
  vi.useRealTimers();
});

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={client}><ObservabilityFixtures api={{ ...createFixtureApi(), getReleaseSkew }}>{children}</ObservabilityFixtures></QueryClientProvider>;
}
async function advance(ms: number) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms); });
}

it("refreshes mounted readers on the generated key once per minute through a promotion", async () => {
  const hook = renderHook(() => ({ ...useReleaseSkew("org", "project", "env", 3_600_000) }), { wrapper });
  renderHook(() => ({ ...useReleaseSkew("org", "project", "env", 3_600_000) }), { wrapper });
  await advance(10);
  expect(hook.result.current.data?.liveRelease).toBe("v1");
  expect(getReleaseSkew).toHaveBeenCalledTimes(1);
  getReleaseSkew.mockResolvedValue({ ...response, liveRelease: "v2", backends: [{ service: "api", release: "v2", requests: 10, lastSeenMs: 1_800_000_060_000 }] });
  await advance(60_000);
  expect(getReleaseSkew).toHaveBeenCalledTimes(2);
  expect(hook.result.current.data?.liveRelease).toBe("v2");
  expect(hook.result.current.data?.backends[0]?.release).toBe("v2");
  const key = observabilityServiceKeys.getReleaseSkew(releaseSkewRequest({ orgId: "org", projectId: "project", envId: "env", lastMs: 3_600_000 }));
  expect(client.getQueryState(key)?.status).toBe("success");
});

it.each([Code.Unimplemented, Code.PermissionDenied, Code.Unauthenticated, Code.FailedPrecondition, Code.InvalidArgument])("stops polls after non-retryable code %s, even with cached data", async (code) => {
  const hook = renderHook(() => ({ ...useReleaseSkew("org", undefined, "env", 3_600_000) }), { wrapper });
  await advance(10);
  getReleaseSkew.mockRejectedValue(new ConnectError("refused", code));
  await advance(60_000);
  expect(hook.result.current.error).toBeInstanceOf(ConnectError);
  expect(getReleaseSkew).toHaveBeenCalledTimes(2);
  await advance(180_000);
  expect(getReleaseSkew).toHaveBeenCalledTimes(2);
});

it("does not poll a disabled read and drops the old environment subscription", async () => {
  const hook = renderHook(({ envId }: { envId: string | null }) => ({ ...useReleaseSkew("org", undefined, envId, 3_600_000) }), { wrapper, initialProps: { envId: null as string | null } });
  await advance(60_000);
  expect(getReleaseSkew).not.toHaveBeenCalled();
  hook.rerender({ envId: "env" });
  await advance(10);
  expect(getReleaseSkew).toHaveBeenCalledTimes(1);
  hook.rerender({ envId: null });
  await advance(120_000);
  expect(getReleaseSkew).toHaveBeenCalledTimes(1);
});
