// Copyright (c) 2026 Reliant Labs

import type { ReactNode } from "react";
import { createRouterTransport } from "@connectrpc/connect";
import { QueryClient } from "@tanstack/react-query";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { BillingService, type GetProjectCostResponse, type GetStorageUsageResponse } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { billingServiceKeys } from "@/hooks/controlplane/billing-service-hooks_gen";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { useProjectCost, useStorageUsage } from "../organization-usage-queries";

function setup(id: string, usedBytes: bigint) {
  const arrivals: { method: string; orgId: string; projectId?: string }[] = [];
  const transport = createRouterTransport((router) => router.service(BillingService, {
    getStorageUsage: (request) => {
      arrivals.push({ method: "storage", orgId: request.orgId });
      return { pool: { usedBytes } };
    },
    getProjectCost: (request) => {
      arrivals.push({ method: "project", orgId: request.orgId, projectId: request.projectId });
      return { currency: id };
    },
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } });
  const scope = createTransportScope({ id, transport, queryClient: client });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <TransportScopeProvider scope={scope}>{children}</TransportScopeProvider>
  );
  return { arrivals, client, wrapper };
}

interface BillingProps {
  orgId: string | null;
  projectId: string | null;
}

function useBilling(orgId: string | null, projectId: string | null) {
  return { storage: useStorageUsage(orgId), project: useProjectCost(orgId, projectId) };
}

afterEach(cleanup);

describe("organization billing reads on generated hooks", () => {
  it("uses each isolated scope's transport and cache, even for identical requests", async () => {
    const a = setup("scope-a", 11n);
    const b = setup("scope-b", 22n);
    const first = renderHook(() => useBilling("org-a", "shop"), { wrapper: a.wrapper });
    const second = renderHook(() => useBilling("org-a", "shop"), { wrapper: b.wrapper });

    await waitFor(() => {
      expect(first.result.current.storage.data?.pool?.usedBytes).toBe(11n);
      expect(first.result.current.project.data?.currency).toBe("scope-a");
      expect(second.result.current.storage.data?.pool?.usedBytes).toBe(22n);
      expect(second.result.current.project.data?.currency).toBe("scope-b");
    });
    for (const scope of [a, b]) {
      expect(scope.arrivals).toEqual(expect.arrayContaining([
        { method: "storage", orgId: "org-a" },
        { method: "project", orgId: "org-a", projectId: "shop" },
      ]));
      expect(scope.arrivals).toHaveLength(2);
    }
    const storageKey = billingServiceKeys.getStorageUsage({ orgId: "org-a" });
    const projectKey = billingServiceKeys.getProjectCost({ orgId: "org-a", projectId: "shop" });
    expect(a.client.getQueryData<GetStorageUsageResponse>(storageKey)?.pool?.usedBytes).toBe(11n);
    expect(b.client.getQueryData<GetStorageUsageResponse>(storageKey)?.pool?.usedBytes).toBe(22n);
    expect(a.client.getQueryData<GetProjectCostResponse>(projectKey)?.currency).toBe("scope-a");
    expect(b.client.getQueryData<GetProjectCostResponse>(projectKey)?.currency).toBe("scope-b");
  });

  it("waits for explicit IDs and keeps each organization's generated cache entries separate", async () => {
    const { arrivals, client, wrapper } = setup("billing", 33n);
    // Typed, so the props are not inferred from the nulls they start as.
    const initialProps: BillingProps = { orgId: null, projectId: null };
    const { result, rerender } = renderHook(({ orgId, projectId }: BillingProps) => useBilling(orgId, projectId), { wrapper, initialProps });
    expect(result.current.storage.fetchStatus).toBe("idle");
    expect(result.current.project.fetchStatus).toBe("idle");
    expect(arrivals).toEqual([]);

    rerender({ orgId: "org-a", projectId: null });
    await waitFor(() => expect(result.current.storage.isSuccess).toBe(true));
    expect(arrivals).toEqual([{ method: "storage", orgId: "org-a" }]);
    expect(result.current.project.fetchStatus).toBe("idle");

    rerender({ orgId: "org-a", projectId: "shop" });
    await waitFor(() => expect(result.current.project.isSuccess).toBe(true));
    rerender({ orgId: "org-b", projectId: "shop" });
    await waitFor(() => {
      expect(result.current.storage.isSuccess).toBe(true);
      expect(result.current.project.isSuccess).toBe(true);
    });
    expect(arrivals).toHaveLength(4);
    expect(arrivals).toEqual(expect.arrayContaining([
      { method: "storage", orgId: "org-b" },
      { method: "project", orgId: "org-b", projectId: "shop" },
    ]));
    for (const orgId of ["org-a", "org-b"]) {
      expect(client.getQueryData<GetStorageUsageResponse>(billingServiceKeys.getStorageUsage({ orgId }))?.pool?.usedBytes).toBe(33n);
      expect(client.getQueryData<GetProjectCostResponse>(billingServiceKeys.getProjectCost({ orgId, projectId: "shop" }))?.currency).toBe("billing");
    }
  });
});
