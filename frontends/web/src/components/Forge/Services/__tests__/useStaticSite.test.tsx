// Copyright (c) 2026 Reliant Labs

/**
 * A static site's hosting reads across an org switch: their keys name the
 * org, the traffic range goes back to the default in the new org, and no
 * render after the switch shows the previous org's answer (from the cache or
 * as a placeholder) while the new org's read is still in flight.
 */

import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, renderHook, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { staticSiteServiceKeys } from "@/hooks/controlplane/static-site-service-hooks_gen";
import { setTransport } from "@/lib/connect";
import { useRouteOrgScope } from "@/lib/routeOrg";
import { mockTransport } from "@/lib/test-utils";

import { staticSiteRequest, staticSiteTrafficRequest, useStaticSite, useStaticSiteTraffic, useTrafficRange } from "../useStaticSite";

const TARGET = { envId: "env-prod", frontend: "shop-web" };
const member = (id: string) => ({ scope: { kind: "member" as const, org: { id, slug: id } } });

/** Each org's answer carries its org: GetStaticSite in `frontend`, traffic in `historyDays` (a: 7, b: 30). */
const HISTORY_DAYS: Record<string, number> = { "org-a": 7, "org-b": 30 };

let queryClient: QueryClient;
let routeBefore: ReturnType<typeof useRouteOrgScope.getState>;
/** Org b's answers wait for this, so the test can look at the renders while its reads are in flight. */
let releaseB: () => void;

beforeEach(() => {
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  routeBefore = useRouteOrgScope.getState();
  useRouteOrgScope.setState(member("org-a"));
  const gateB = new Promise<void>((resolve) => (releaseB = resolve));
  const answer = async <T,>(orgId: string, value: T): Promise<T> => {
    if (orgId === "org-b") await gateB;
    return value;
  };
  setTransport(
    mockTransport({
      "StaticSiteService.GetStaticSite": (req: { orgId?: string; environmentId: string }) => answer(req.orgId ?? "", { environmentId: req.environmentId, frontend: `site of ${req.orgId}` }),
      "StaticSiteService.GetStaticSiteTraffic": (req: { orgId?: string; environmentId: string }) =>
        answer(req.orgId ?? "", { environmentId: req.environmentId, historyDays: HISTORY_DAYS[req.orgId ?? ""] ?? 0, historyClamped: true }),
    } as never)
  );
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  useRouteOrgScope.setState(routeBefore);
});

const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;

describe("useStaticSite / useStaticSiteTraffic across orgs", () => {
  it("key their reads by the org", () => {
    expect(staticSiteServiceKeys.getStaticSite(staticSiteRequest(TARGET, "org-a"))).not.toEqual(staticSiteServiceKeys.getStaticSite(staticSiteRequest(TARGET, "org-b")));
    expect(staticSiteRequest(TARGET, "org-a")).toMatchObject({ orgId: "org-a" });
    expect(staticSiteTrafficRequest(TARGET, "30d", "org-b")).toMatchObject({ orgId: "org-b" });
  });

  it("never show the previous org's answer after a switch, cached or in flight", async () => {
    /** Every render's org and what it showed. */
    const seen: { org: string | null; site: string | undefined; days: number | undefined; range: string }[] = [];
    function Probe() {
      const org = useRouteOrgScope((s) => (s.scope.kind === "member" ? s.scope.org.id : null));
      const [range, setRange] = useTrafficRange();
      const site = useStaticSite(TARGET);
      const traffic = useStaticSiteTraffic(TARGET, range);
      seen.push({ org, site: site.data?.frontend, days: traffic.data?.historyDays, range });
      return (
        <button type="button" onClick={() => setRange("30d")} data-testid="probe">
          {site.data?.frontend ?? "loading"}
        </button>
      );
    }
    render(<Probe />, { wrapper });
    await waitFor(() => expect(screen.getByTestId("probe")).toHaveTextContent("site of org-a"));

    // A range chosen in org a, read in org a.
    act(() => screen.getByTestId("probe").click());
    await waitFor(() => expect(seen.at(-1)).toMatchObject({ org: "org-a", range: "30d", days: 7 }));

    seen.length = 0;
    act(() => useRouteOrgScope.setState(member("org-b")));
    // b's reads are in flight: nothing of a's on screen, and the range is b's default.
    await waitFor(() => expect(seen.at(-1)).toMatchObject({ org: "org-b", site: undefined, days: undefined, range: "7d" }));
    act(() => releaseB());
    await waitFor(() => expect(seen.at(-1)).toMatchObject({ org: "org-b", site: "site of org-b", days: 30, range: "7d" }));

    // Back in a, a's cached answer may show again; b's never does.
    act(() => useRouteOrgScope.setState(member("org-a")));
    await waitFor(() => expect(seen.at(-1)).toMatchObject({ org: "org-a", site: "site of org-a", days: 7 }));

    for (const render of seen) {
      if (render.site) expect(render.site).toBe(`site of ${render.org}`);
      if (render.days !== undefined) expect(render.days).toBe(HISTORY_DAYS[render.org ?? ""]);
    }
  });

  it("useTrafficRange: a range chosen in one org reads as the default in another", () => {
    const { result, rerender } = renderHook(() => useTrafficRange(), { wrapper });
    expect(result.current[0]).toBe("7d");
    act(() => result.current[1]("24h"));
    expect(result.current[0]).toBe("24h");
    act(() => useRouteOrgScope.setState(member("org-b")));
    rerender();
    expect(result.current[0]).toBe("7d");
    act(() => result.current[1]("30d"));
    expect(result.current[0]).toBe("30d");
  });
});
