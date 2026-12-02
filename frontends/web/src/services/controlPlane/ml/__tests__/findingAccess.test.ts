// Copyright (c) 2026 Reliant Labs

import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { readMl, type MlMethod } from "../mlApi";

const methods = ["assignMlFinding", "snoozeMlFinding", "resolveMlFinding", "reopenMlFinding", "listMlFindingHistory"] as const satisfies readonly MlMethod[];

// These are client contract tests, not a replacement for server auth tests:
// refusals must stay errors, and even an untyped caller cannot override the
// organization supplied by the gate with an orgId in the request payload.
describe.each(methods)("finding access: %s", (method) => {
  it.each([Code.Unauthenticated, Code.PermissionDenied])("propagates server refusal %s instead of returning findings or a compatibility fallback", async (code) => {
    let calls = 0;
    const denied = new ConnectError("access denied", code);
    const refuse = () => {
      calls++;
      throw denied;
    };
    const transport = createRouterTransport(({ service }) => {
      service(MlEarlyAccessService, {
        assignMlFinding: refuse,
        snoozeMlFinding: refuse,
        resolveMlFinding: refuse,
        reopenMlFinding: refuse,
        listMlFindingHistory: refuse,
      });
    });
    const req = { findingId: "same-id", reason: "reviewed" };
    await expect(readMl("org-a", method, req, undefined, transport)).rejects.toMatchObject({ code });
    expect(calls).toBe(1);
  });

  it("sends the gate's organization on each call, even for the same finding ID", async () => {
    const received: string[] = [];
    const record = (req: { orgId: string }) => {
      received.push(req.orgId);
      return {};
    };
    const transport = createRouterTransport(({ service }) => {
      service(MlEarlyAccessService, {
        assignMlFinding: record,
        snoozeMlFinding: record,
        resolveMlFinding: record,
        reopenMlFinding: record,
        listMlFindingHistory: record,
      });
    });
    const req = { findingId: "same-id", reason: "reviewed", orgId: "org-injected" };
    for (const org of ["org-a", "org-b"]) {
      await expect(readMl(org, method, req, undefined, transport)).resolves.toMatchObject({ kind: "ok" });
    }
    expect(received).toEqual(["org-a", "org-b"]);
  });
});
