// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import {
  ConnectionGrantRequestSchema,
  ConnectionGrantRequestStatus,
  ConnectionGrantSchema,
  WorkflowSource,
} from "@/gen/reliant/v1/connection_pb";
import { ListWorkflowsResponseSchema } from "@/gen/reliant/v1/workflow_pb";
import { ListSharedWorkflowDraftsResponseSchema } from "@/gen/reliant/v1/sharing_pb";

import {
  accountChoicesOf,
  grantFromProto,
  grantRequestFromProto,
  isGrantDigestChanged,
  isStaleGrantRequest,
  projectChoicesOf,
  shortDigest,
  targetOfVersion,
  workflowLabel,
} from "../connection-access-queries";
import { highlightedLines } from "@/components/Settings/connections/WorkflowDigestReview";

describe("connection access helpers", () => {
  it("shows a digest as its scheme and six hex digits", () => {
    expect(shortDigest("wfc1:3f9a1c7e52d4b08a")).toBe("wfc1:3f9a1c…");
    expect(shortDigest("wfc1:3f9a")).toBe("wfc1:3f9a");
    expect(shortDigest("")).toBe("");
  });

  it("reads the stale and digest-changed refusals by their reason, never their message", () => {
    const stale = new ConnectError("anything", Code.FailedPrecondition, { "x-forge-error-reason": "connection_grant_request_stale" });
    const changed = new ConnectError("anything", Code.FailedPrecondition, { "x-forge-error-reason": "connection_grant_digest_changed" });
    const other = new ConnectError("the workflow changed since this request", Code.FailedPrecondition);
    expect(isStaleGrantRequest(stale)).toBe(true);
    expect(isStaleGrantRequest(other)).toBe(false);
    expect(isGrantDigestChanged(changed)).toBe(true);
    expect(isGrantDigestChanged(stale)).toBe(false);
  });

  it("maps a grant's principal, and an attended-agent grant", () => {
    const workflow = grantFromProto(
      create(ConnectionGrantSchema, {
        id: "g1",
        principal: { case: "workflow", value: { source: WorkflowSource.PROJECT, projectId: "p", path: ".reliant/workflows/x.yaml", definitionDigest: "wfc1:ab", displayName: "" } },
        grantedBy: "u1",
        createdAt: timestampFromMs(Date.UTC(2026, 11, 1)),
      }),
    );
    expect(workflow.principal).toMatchObject({ kind: "workflow", source: "project", path: ".reliant/workflows/x.yaml", digest: "wfc1:ab" });
    expect(workflow.createdAt).toBe("2026-12-01T00:00:00.000Z");
    expect(workflow.revokedAt).toBe("");
    expect(workflowLabel(workflow.principal.kind === "workflow" ? workflow.principal : null)).toBe(".reliant/workflows/x.yaml");
    expect(grantFromProto(create(ConnectionGrantSchema, { id: "g2", principal: { case: "attendedAgent", value: {} } })).principal).toEqual({ kind: "attended_agent" });
  });

  it("maps a request's status, and the workflow it names back to a target", () => {
    const request = grantRequestFromProto(
      create(ConnectionGrantRequestSchema, {
        id: "r1",
        status: ConnectionGrantRequestStatus.STALE,
        workflow: { source: WorkflowSource.ACCOUNT, workflowId: "wfd-1", definitionDigest: "wfc1:cd", displayName: "Sync" },
      }),
    );
    expect(request.status).toBe("stale");
    expect(targetOfVersion(request.workflow!)).toEqual({ source: "account", workflowId: "wfd-1" });
    expect(targetOfVersion({ ...request.workflow!, source: "project", projectId: "", path: "" })).toBeNull();
  });

  it("offers the caller's saved workflows in the org and the ones teammates shared, once each", () => {
    const own = create(ListWorkflowsResponseSchema, {
      workflows: [
        { name: "sync", title: "Sync", source: "user", draftId: "wfd-1", orgId: "org-a" },
        { name: "other-org", source: "user", draftId: "wfd-2", orgId: "org-b" },
        { name: "agent", source: "builtin" },
        { name: "report", source: "project" },
      ],
    });
    const shared = create(ListSharedWorkflowDraftsResponseSchema, {
      workflows: [
        { id: "wfd-1", name: "Sync", userId: "u-me" },
        { id: "wfd-9", name: "Enrich", userId: "u-maya" },
      ],
    });
    expect(accountChoicesOf(own, shared, "org-a")).toEqual([
      { workflowId: "wfd-9", name: "Enrich", ownerUserId: "u-maya" },
      { workflowId: "wfd-1", name: "Sync", ownerUserId: "" },
    ]);
    expect(projectChoicesOf(own)).toEqual([{ name: "report", path: ".reliant/workflows/report.yaml" }]);
  });

  it("highlights each referenced step's block in the YAML, and nothing else", () => {
    const yaml = ["nodes:", "  - id: a", "    uses: x", "", "  - id: b", "    with:", "      url: https://h", "  - id: c", "    uses: y"].join("\n");
    const ref = { workflowRef: "", nodeId: "b", nodeKind: "http/request@1", urlHosts: ["h"], line: 5 };
    expect([...highlightedLines(yaml, [ref]).keys()]).toEqual([5, 6, 7]);
    expect(highlightedLines(yaml, [{ ...ref, line: 0 }]).size).toBe(0);
  });
});
