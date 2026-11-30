// Copyright (c) 2025 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";

import { GetVulnerabilitySummaryResponseSchema, VulnerabilityService } from "@/gen/controlplane/services/vulnerability/v1/vulnerability_pb";
import { vulnKeys } from "@/hooks/vulnerability-queries";
import { transport as appTransport } from "@/lib/connect";

import { controlPlaneVulnerabilityApi, useVulnerabilityApi, VulnerabilityApiProvider, vulnerabilityApiOf } from "../VulnerabilityApiContext";
import type { CallOptions, SummaryRequest } from "../types";
import { getVulnerabilitySummary } from "../vulnerabilityApi";

describe("deprecated vulnerability compatibility exports", () => {
  it("retains the legacy query key shapes", () => {
    const base = ["vulnerabilities", "org", "project"];
    const filters = { fixable: false };
    expect(vulnKeys.all(null, "project")).toEqual(["vulnerabilities", "", "project"]);
    expect(vulnKeys.all("org", "project")).toEqual(base);
    expect(vulnKeys.summary("org", "project", "env")).toEqual([...base, "summary", "env"]);
    expect(vulnKeys.list("org", "project", filters)).toEqual([...base, "list", filters]);
    expect(vulnKeys.detail("org", "project", "CVE-1")).toEqual([...base, "detail", "CVE-1"]);
    expect(vulnKeys.release("org", "project", "v1", "env")).toEqual([...base, "release", "v1", "env"]);
  });

  it("retains scoped reads, memoized APIs, call options and provider overrides", async () => {
    let received: unknown;
    let signal: AbortSignal | undefined;
    const transport = createRouterTransport(({ service }) => {
      service(VulnerabilityService, {
        getVulnerabilitySummary: (req) => {
          received = req;
          return create(GetVulnerabilitySummaryResponseSchema);
        },
      });
    });
    const scopedTransport = {
      ...transport,
      unary: ((...args: Parameters<typeof transport.unary>) => {
        signal = args[1];
        return transport.unary(...args);
      }) as typeof transport.unary,
    };
    const req: SummaryRequest = { orgId: "org", project: "project", environmentId: "env" };
    const opts: CallOptions = { signal: new AbortController().signal };
    await getVulnerabilitySummary(req, opts, scopedTransport);
    expect(received).toMatchObject(req);
    expect(signal).toBe(opts.signal);
    const api = vulnerabilityApiOf(scopedTransport);
    expect(vulnerabilityApiOf(scopedTransport)).toBe(api);
    expect(vulnerabilityApiOf(appTransport)).toBe(controlPlaneVulnerabilityApi);
    const wrapper = ({ children }: { children: ReactNode }) => <VulnerabilityApiProvider api={api}>{children}</VulnerabilityApiProvider>;
    const { result, unmount } = renderHook(() => useVulnerabilityApi(), { wrapper });
    expect(result.current).toBe(api);
    await expect(api.getVulnerabilitySummary(req, opts)).resolves.toEqual(await getVulnerabilitySummary(req, opts, scopedTransport));
    unmount();
  });
});
