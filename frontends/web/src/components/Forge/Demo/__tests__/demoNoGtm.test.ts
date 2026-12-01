// Copyright (c) 2026 Reliant Labs

/**
 * The public demo answers GTM as an org without it. The demo build replaces
 * fixtures/shop/handlers/reliant/gtm.ts with its twin (gtm.demo.ts,
 * vite-plugin-demo-bundle.ts); vitest has no twins, so this mocks the module
 * with the twin and drives the demo's real transport: GetGtmAccess says not
 * enabled, and no other GTM rpc answers, writes included.
 */

import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { describe, expect, it, vi } from "vitest";

vi.mock("@/fixtures/shop/handlers/reliant/gtm", () => import("@/fixtures/shop/handlers/reliant/gtm.demo"));

import { DEMO_ORG } from "@/fixtures/shop/shopStory";
import { GtmService } from "@/gen/reliant/v1/gtm_pb";

import { createDemoTransport } from "../demoTransport";

describe("the demo transport with GTM's demo twin", () => {
  const gtm = createClient(GtmService, createDemoTransport({ source: "fixtures", url: "" }));

  it("says GTM is not enabled for the demo's org", async () => {
    expect((await gtm.getGtmAccess({ orgId: DEMO_ORG })).enabled).toBe(false);
  });

  it("answers no other GTM rpc: no sample data, no write", async () => {
    const code = (p: Promise<unknown>) => p.then(() => "answered", (err) => ConnectError.from(err).code);
    expect(await code(gtm.listStrategies({ orgId: DEMO_ORG }))).toBe(Code.Unimplemented);
    expect(await code(gtm.listItems({ orgId: DEMO_ORG }))).toBe(Code.Unimplemented);
    expect(await code(gtm.createStrategy({ orgId: DEMO_ORG }))).toBe(Code.PermissionDenied);
  });
});
