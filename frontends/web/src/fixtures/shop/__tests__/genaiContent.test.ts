// Copyright (c) 2026 Reliant Labs

/**
 * The demo is honest about GenAI content: no shop environment declares
 * genai_content, so the console's real client, reading over the shop pack's
 * transport, hears CAPTURE_OFF — the lens says "Content not captured", never
 * "No content was captured for this step" (a captured-but-empty answer).
 */

import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));

import { DEMO_ORG } from "../shopStory";
import { installOverWire, uninstallOverWire, type OverWire } from "./overWire";

describe("shop pack: GenAIContentService", () => {
  let ow: OverWire;
  beforeAll(() => {
    ow = installOverWire(Date.UTC(2026, 10, 10, 15, 0, 0));
  });
  afterAll(() => uninstallOverWire());

  it("answers capture off, with no content, over the wire", async () => {
    const req = { orgId: DEMO_ORG, envId: "production", traceId: "0123456789abcdef0123456789abcdef" };
    const res = await ow.wire.getGenAIContent(req);
    expect(res).toEqual({ state: "capture-off", items: [], truncated: false });
    expect(res).toEqual(await ow.model.getGenAIContent(req));
  });
});
