// Copyright (c) 2025 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it, vi } from "vitest";

import { ChangeApprovalCardSchema, type ChangeApprovalCard } from "@/gen/reliant/v1/approval_pb";
import { ChangeApprovalGrantError, changeApprovalGrants } from "./changeApprovalGrant";

const launch = create(ChangeApprovalCardSchema, { changeId: "chg-1", action: "launch", expectedRevision: 7n, percentBp: 2500, environment: "prod" });
const rollOut = create(ChangeApprovalCardSchema, { changeId: "chg-2", action: "roll_out", expectedRevision: 3n, variant: "treatment", everyone: true, environment: "prod" });

describe("changeApprovalGrants", () => {
  it("asks for one grant per Forge Change card, and none for any other approval", async () => {
    const grant = vi.fn(async (card: ChangeApprovalCard) => `grant-${card.changeId}`);
    const grants = await changeApprovalGrants([{ id: "a1", changeApproval: launch }, { id: "a2" }, { id: "a3", changeApproval: rollOut }], grant);
    expect(grants).toEqual({ a1: "grant-chg-1", a3: "grant-chg-2" });
    expect(grant).toHaveBeenCalledTimes(2);
    expect(grant).toHaveBeenCalledWith(launch);
    expect(grant).toHaveBeenCalledWith(rollOut);
  });

  it("asks for nothing when no card needs a grant", async () => {
    const grant = vi.fn();
    expect(await changeApprovalGrants([{ id: "a1" }], grant)).toEqual({});
    expect(grant).not.toHaveBeenCalled();
  });

  it("leaves out a card a control plane without the rpc cannot grant", async () => {
    const grant = vi.fn(async (card: ChangeApprovalCard) => {
      if (card.changeId === "chg-1") throw new ConnectError("not implemented", Code.Unimplemented);
      return "grant-2";
    });
    expect(await changeApprovalGrants([{ id: "a1", changeApproval: launch }, { id: "a3", changeApproval: rollOut }], grant)).toEqual({ a3: "grant-2" });
  });

  it("leaves out a card when the control plane has no grants to make (approval_unavailable)", async () => {
    const grant = vi.fn(async () => {
      throw new ConnectError("no grant store", Code.FailedPrecondition, { "x-forge-error-reason": "approval_unavailable" });
    });
    expect(await changeApprovalGrants([{ id: "a1", changeApproval: launch }], grant)).toEqual({});
  });

  it("rejects on any other refusal, saying which card and why", async () => {
    const grant = vi.fn(async () => {
      throw new ConnectError("a person must approve from a browser session", Code.PermissionDenied, { "x-forge-error-reason": "person_session_required" });
    });
    const err = await changeApprovalGrants([{ id: "a1", changeApproval: launch }], grant).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ChangeApprovalGrantError);
    expect((err as Error).message).toBe(
      "The control plane did not grant the launch in prod, so the card was not approved: a person must approve from a browser session",
    );
  });
});
