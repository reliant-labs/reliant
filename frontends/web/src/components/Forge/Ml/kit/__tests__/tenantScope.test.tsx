// Copyright (c) 2026 Reliant Labs

/**
 * The ML reads are the gate's org's, on the wire. Org-wide events
 * (SearchLogs) and alerts (ListAlerts) carry no per-record org label to
 * filter on in the browser: the org is the read's scope, and control-plane
 * answers it from that org's tenant only (obsread.Admit checks membership,
 * then ConnFor(orgID) opens the org's own store; ListAlerts reads
 * LoadOwner(orgId)). So what the client owes is that every read names the
 * gate's org, never another one and never none.
 */

import "@/components/Forge/Ml/__tests__/jsdomShims";
import { createRouterTransport } from "@connectrpc/connect";
import { renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";

import { AlertingService, type ListAlertsRequest } from "@/gen/controlplane/services/alerting/v1/alerting_pb";
import { ObservabilityService, type SearchLogsRequest } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { createTestQueryClient } from "@/test/renderWithQuery";

import { MlGateContext } from "../../MlParts";
import { ORG_SUBJECT, useMlAlerts, useMlEvents } from "../telemetry";

function harness(orgId: string) {
  const seen = { logs: [] as string[], alerts: [] as string[] };
  const transport = createRouterTransport((router) => {
    router.service(ObservabilityService, {
      searchLogs: (req: SearchLogsRequest) => {
        seen.logs.push(req.scope?.orgId ?? "");
        return { logs: [] };
      },
    } as never);
    router.service(AlertingService, {
      listAlerts: (req: ListAlertsRequest) => {
        seen.alerts.push(req.orgId);
        return { alerts: [] };
      },
    } as never);
  });
  const client = createTestQueryClient();
  const scope = createTransportScope({ id: "ml-tenant-scope", transport, queryClient: client });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <TransportScopeProvider scope={scope}>
      <MlGateContext.Provider value={{ orgId, reportNotEntitled: () => undefined }}>{children}</MlGateContext.Provider>
    </TransportScopeProvider>
  );
  return { seen, wrapper };
}

describe("ML org-wide reads are scoped to the gate's org", () => {
  it("asks for the org's events, and only its", async () => {
    const { seen, wrapper } = harness("org-a");
    const { result } = renderHook(() => useMlEvents(ORG_SUBJECT), { wrapper });
    await waitFor(() => expect(result.current.data).toEqual({ kind: "ok", data: { events: [] } }));
    expect(seen.logs.length).toBeGreaterThan(0);
    expect(new Set(seen.logs)).toEqual(new Set(["org-a"]));
  });

  it("asks for the org's alerts, and only its", async () => {
    const { seen, wrapper } = harness("org-a");
    const { result } = renderHook(() => useMlAlerts(ORG_SUBJECT), { wrapper });
    await waitFor(() => expect(result.current.data).toEqual({ kind: "ok", data: { alerts: [] } }));
    expect(seen.alerts.length).toBeGreaterThan(0);
    expect(new Set(seen.alerts)).toEqual(new Set(["org-a"]));
  });
});
