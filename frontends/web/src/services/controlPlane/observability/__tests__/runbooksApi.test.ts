// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  ListPagesRequestSchema,
  ResolvePagesRequestSchema,
  RunbookAuthorKind,
  RunbookKind,
  RunbookPageSchema,
  RunbookTrust,
} from "@/gen/controlplane/services/runbooks/v1/runbooks_pb";

import { hasResolveKey, listPagesRequest, mapPage, putPageRequest, resolvePagesRequest, reviewRevisionRequest } from "../runbooksApi";

describe("RunbooksService mapping", () => {
  it("maps a page and its revision into the console's model", () => {
    const wire = create(RunbookPageSchema, {
      id: "pg-1",
      name: "alerts/error-rate",
      description: "Error rate high",
      kind: RunbookKind.ALERT,
      binds: { alerts: ["error-rate"], envs: ["prod"] },
      links: ["services/orders"],
      revision: {
        id: "rev-2",
        number: 2,
        content: "---\nname: alerts/error-rate\n---\nbody",
        contentHash: "sha256:abc",
        author: { kind: RunbookAuthorKind.AGENT, userId: "u-ana", email: "ana@shop.dev", agentRunId: "run-42" },
        sources: { issueIds: ["iss-1"], prUrls: ["https://github.com/acme/shop/pull/7"] },
        trust: RunbookTrust.REVIEWED,
        review: { reviewerEmail: "bo@shop.dev", reviewedAt: { seconds: 1_700_000_000n, nanos: 0 }, contentHash: "sha256:abc" },
        createdAt: { seconds: 1_700_000_000n, nanos: 0 },
      },
    });
    const page = mapPage(wire, ["alert"]);
    expect(page).toMatchObject({
      name: "alerts/error-rate",
      kind: "alert",
      store: "hosted",
      binds: { alerts: ["error-rate"], services: [], issues: [], envs: ["prod"] },
      links: ["services/orders"],
      matched: ["alert"],
    });
    expect(page.revision).toMatchObject({
      number: 2,
      trust: "reviewed",
      author: { kind: "agent", agentRunId: "run-42", email: "ana@shop.dev" },
      sources: { issueIds: ["iss-1"], traceIds: [], prUrls: ["https://github.com/acme/shop/pull/7"], chatIds: [] },
      review: { reviewerEmail: "bo@shop.dev", reviewedMs: 1_700_000_000_000, contentHash: "sha256:abc" },
      createdMs: 1_700_000_000_000,
    });
  });

  it("never presents an unknown trust state as reviewed, and lists an unknown kind with the pages", () => {
    const page = mapPage(create(RunbookPageSchema, { name: "x", kind: RunbookKind.UNSPECIFIED, revision: { trust: RunbookTrust.UNSPECIFIED } }));
    expect(page.kind).toBe("page");
    expect(page.revision?.trust).toBe("unreviewed");
  });
});

describe("RunbooksService requests", () => {
  it("lists with only the filters that are set", () => {
    const req = create(ListPagesRequestSchema, listPagesRequest("org-1", "shop", { kind: "service", text: "  orders " }));
    expect(req).toMatchObject({ orgId: "org-1", projectId: "shop", kind: RunbookKind.SERVICE, text: "orders", pageSize: 500 });
    expect(req.trust).toBeUndefined();
  });

  it("resolves by the keys named; the console's `all` applies no env narrowing", () => {
    expect(create(ResolvePagesRequestSchema, resolvePagesRequest("org-1", "shop", { alert: "error-rate", env: "all" }))).toMatchObject({ alert: "error-rate", env: "", service: "", issue: "" });
    expect(resolvePagesRequest("org-1", "shop", { issue: "iss-1", env: "prod" })).toMatchObject({ issue: "iss-1", env: "prod" });
    expect(hasResolveKey({ env: "prod" })).toBe(false);
    expect(hasResolveKey({ issueFingerprint: "fp" })).toBe(true);
  });

  it("writes on top of the revision edited, and reviews the hash read", () => {
    expect(putPageRequest("org-1", "shop", { content: "doc", baseRevisionId: "rev-1", message: "  why " })).toEqual({ orgId: "org-1", projectId: "shop", content: "doc", baseRevisionId: "rev-1", message: "why" });
    expect(reviewRevisionRequest("org-1", { id: "rev-1", contentHash: "sha256:abc" })).toEqual({ orgId: "org-1", revisionId: "rev-1", contentHash: "sha256:abc" });
  });
});
