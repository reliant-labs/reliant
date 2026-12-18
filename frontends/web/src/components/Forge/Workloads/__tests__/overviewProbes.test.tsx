// Copyright (c) 2026 Reliant Labs

import type { ReactNode } from "react";
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { expect, it, vi } from "vitest";

import { mockTransport } from "@/lib/test-utils";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { useReleasesAcross } from "../blend/overviewProbes";
import { groupReleases } from "../overviewCompose";

vi.mock("uplot", () => ({ default: vi.fn() }));

vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => ({ ready: true, orgId: "org-releases", error: null, retry: () => {} }),
}));

it("pages beyond twenty records and completes membership even after five distinct versions", async () => {
  const apps = Array.from({ length: 8 }, (_, i) => `app-${i}`);
  const records = ["v5", "v4", "v3", "v2", "v1", "v0"].flatMap((version) =>
    apps.map((project) => ({ id: `${version}-${project}`, project, version })),
  );
  // This older cut belongs to a displayed version, not the intervening v0.
  records.push({ id: "v5-late-app", project: "late-app", version: "v5" });
  const list = vi.fn((input: unknown) => {
    const req = input as { beforeReleaseId?: string; projects: string[]; limit: number };
    expect(req.projects).toEqual([...apps, "late-app"].sort());
    expect(req.limit).toBe(20);
    const start = req.beforeReleaseId ? records.findIndex((release) => release.id === req.beforeReleaseId) + 1 : 0;
    const releases = records.slice(start, start + req.limit);
    return { releases, nextBeforeReleaseId: start + releases.length < records.length ? releases.at(-1)!.id : "" };
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const scope = createTransportScope({
    id: "overview-release-membership",
    queryClient: client,
    transport: mockTransport({ "DeployService.ListReleases": list }),
  });
  const wrapper = ({ children }: { children: ReactNode }) => <TransportScopeProvider scope={scope}>{children}</TransportScopeProvider>;
  const { result, unmount } = renderHook(() => useReleasesAcross([...apps, "late-app"]), { wrapper });
  try {
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(list).toHaveBeenCalledTimes(3);
    const groups = groupReleases(result.current.data!, (release) => release.project, (app) => app === "late-app" ? ["prod"] : [], 5);
    expect(groups.map((group) => group.version)).toEqual(["v5", "v4", "v3", "v2", "v1"]);
    // v3 straddles the first twenty-record boundary.
    expect(groups[2]!.apps.map(({ app }) => app)).toEqual(apps);
    expect(groups[0]!.apps.map(({ app }) => app)).toEqual([...apps, "late-app"]);
    expect(groups[0]!.live).toEqual(["prod"]);
  } finally {
    unmount();
    client.clear();
  }
});
