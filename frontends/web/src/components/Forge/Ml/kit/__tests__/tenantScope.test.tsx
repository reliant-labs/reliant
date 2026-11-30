// Copyright (c) 2026 Reliant Labs

/**
 * The ML reads are the gate's org's, on the wire and in the cache. Org-wide
 * events (SearchLogs) and alerts (ListAlerts) carry no per-record org label
 * to filter on in the browser: the org is the read's scope, and control-plane
 * answers it from that org's tenant only (obsread.Admit checks membership,
 * then ConnFor(orgID) opens the org's own store; ListAlerts reads
 * LoadOwner(orgId)). So what the client owes, and what this pins, is:
 *   - every read names the gate's org, never another one and never none;
 *   - a server that answers each org with its own records shows each org
 *     only its own, and switching orgs with every read populated never
 *     renders the previous org's events, alerts or ML rows, not even for one
 *     frame (every key carries the org; nothing keeps the old org's data as
 *     a placeholder).
 */

import "@/components/Forge/Ml/__tests__/jsdomShims";
import { createRouterTransport } from "@connectrpc/connect";
import { renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";

import { AlertingService, type ListAlertsRequest } from "@/gen/controlplane/services/alerting/v1/alerting_pb";
import { ObservabilityService, type SearchLogsRequest } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { MlApiProvider, type MlApi } from "@/services/controlPlane/ml/MlApiContext";
import { MlSubjectKind } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { EVENT_NAME_ATTR, subjectAlertLabels } from "@/services/controlPlane/ml/telemetry";
import { createTestQueryClient } from "@/test/renderWithQuery";

import { MlGateContext } from "../../MlParts";
import { ORG_SUBJECT, useMlAlerts, useMlEvents } from "../telemetry";
import { useMl } from "../useMl";

/** A control plane whose tenants are disjoint: each org's answer names that org, and nothing else. */
function harness() {
  const seen = { logs: [] as string[], alerts: [] as string[], reads: [] as string[] };
  const transport = createRouterTransport((router) => {
    router.service(ObservabilityService, {
      searchLogs: (req: SearchLogsRequest) => {
        const org = req.scope?.orgId ?? "";
        seen.logs.push(org);
        return { logs: [{ body: `${org} event`, attributes: { [EVENT_NAME_ATTR]: "ml.run.started" } }] };
      },
    } as never);
    router.service(AlertingService, {
      listAlerts: (req: ListAlertsRequest) => {
        seen.alerts.push(req.orgId);
        return { alerts: [{ rule: `${req.orgId} alert`, state: "firing", labels: subjectAlertLabels({ kind: MlSubjectKind.RUN, id: "run_1" }) }] };
      },
    } as never);
  });
  const mlApi: MlApi = {
    getMyOrgEntitlements: async () => [],
    requestOrgEntitlement: async () => {
      throw new Error("not used");
    },
    read: (async (orgId: string) => {
      seen.reads.push(orgId);
      return { kind: "ok", data: { services: [{ id: `${orgId} service` }] } };
    }) as unknown as MlApi["read"],
  };
  const client = createTestQueryClient();
  const scope = createTransportScope({ id: "ml-tenant-scope", transport, queryClient: client });
  const org = { current: "org-a" };
  const wrapper = ({ children }: { children: ReactNode }) => (
    <TransportScopeProvider scope={scope}>
      <MlApiProvider api={mlApi}>
        <MlGateContext.Provider value={{ orgId: org.current, reportNotEntitled: () => undefined }}>{children}</MlGateContext.Provider>
      </MlApiProvider>
    </TransportScopeProvider>
  );
  return { seen, wrapper, org };
}

/** Everything the three org-wide reads put on screen, as the org names in it. */
function useOrgWide() {
  const events = useMlEvents(ORG_SUBJECT);
  const alerts = useMlAlerts(ORG_SUBJECT);
  const services = useMl("listMlInferenceServices", {});
  const shown = [
    ...(events.data?.kind === "ok" ? events.data.data.events.map((e) => e.title) : []),
    ...(alerts.data?.kind === "ok" ? alerts.data.data.alerts.map((a) => a.rule) : []),
    ...(services.data?.kind === "ok" ? services.data.data.services.map((s) => s.id) : []),
  ];
  return { shown, complete: shown.length === 3 };
}

const orgsIn = (shown: readonly string[]) => new Set(shown.map((s) => s.split(" ")[0]));

describe("ML org-wide reads are scoped to the gate's org", () => {
  it("ask for the gate's org only, and show only what that org's tenant answers", async () => {
    const { seen, wrapper } = harness();
    const { result } = renderHook(useOrgWide, { wrapper });
    await waitFor(() => expect(result.current.complete).toBe(true));
    expect(orgsIn(result.current.shown)).toEqual(new Set(["org-a"]));
    expect(new Set([...seen.logs, ...seen.alerts, ...seen.reads])).toEqual(new Set(["org-a"]));
  });

  it("never render the previous org's events, alerts or rows after an org switch", async () => {
    const { seen, wrapper, org } = harness();
    const frames: { org: string; shown: string[] }[] = [];
    const { result, rerender } = renderHook(
      () => {
        const r = useOrgWide();
        frames.push({ org: org.current, shown: r.shown });
        return r;
      },
      { wrapper },
    );
    await waitFor(() => expect(result.current.complete).toBe(true));

    org.current = "org-b";
    rerender();
    await waitFor(() => expect(result.current.complete).toBe(true));
    expect(orgsIn(result.current.shown)).toEqual(new Set(["org-b"]));
    // Every frame drawn for org-b, from the first, holds org-b's records or none.
    const afterSwitch = frames.filter((f) => f.org === "org-b");
    expect(afterSwitch.length).toBeGreaterThan(0);
    for (const f of afterSwitch) expect([...orgsIn(f.shown)].filter((o) => o !== "org-b")).toEqual([]);
    expect(new Set([...seen.logs, ...seen.alerts, ...seen.reads])).toEqual(new Set(["org-a", "org-b"]));
  });
});
