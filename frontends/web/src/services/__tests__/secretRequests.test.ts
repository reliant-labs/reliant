// Copyright (c) 2025 Reliant Labs

import { describe, expect, it, vi, type Mock } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { CredentialDecision } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";
import { SecretRequestCardSchema, SecretRequestCardStatus } from "@/gen/reliant/v1/approval_pb";
import {
  NOT_ADMIN_MESSAGE,
<<<<<<< HEAD
  NO_VALUE_YET_MESSAGE,
=======
>>>>>>> refs/remotes/origin/main
  STALE_REQUEST_NOTICE,
  decideSecretRequest,
  type SecretDecisionDeps,
} from "../secretRequests";

const card = create(SecretRequestCardSchema, {
  requestId: "req-1",
  environmentId: "env-1",
  environment: "shop/prod",
  secretName: "STRIPE_KEY",
  hosts: ["api.stripe.com"],
  workflow: { definitionDigest: "sha256:abc", displayName: "Nightly billing" },
  status: SecretRequestCardStatus.PENDING,
});

function reasoned(code: Code, reason: string, message = reason): ConnectError {
  return new ConnectError(message, code, { "x-forge-error-reason": reason });
}

type Mocks = Record<keyof SecretDecisionDeps, Mock>;

function deps(overrides: Partial<Mocks> = {}): Mocks & SecretDecisionDeps {
  const d: Mocks = {
    decideCredentialRequest: vi.fn(async (_req: unknown): Promise<unknown> => ({})),
    // The gate: run, and on step_up_required "step up" then retry once.
    withStepUp: vi.fn(async (write: () => Promise<unknown>) => {
      try {
        return await write();
      } catch (err) {
        if (err instanceof ConnectError && err.code === Code.FailedPrecondition) return write();
        throw err;
      }
    }),
    approve: vi.fn(async (_id: string) => {}),
    deny: vi.fn(async (_id: string) => {}),
    ...overrides,
  };
  return d as Mocks & SecretDecisionDeps;
}

describe("decideSecretRequest", () => {
  it("approves at control-plane with the reviewed digest, then closes the reliant approval", async () => {
    const d = deps();
    const order: string[] = [];
    d.decideCredentialRequest.mockImplementation(async () => (order.push("cp"), {}));
    d.approve.mockImplementation(async () => void order.push("reliant"));

    await expect(decideSecretRequest(d, card, "ap-1", "approve")).resolves.toEqual({ notice: null });
    expect(d.decideCredentialRequest).toHaveBeenCalledWith({
      environmentId: "env-1",
      requestId: "req-1",
      decision: CredentialDecision.APPROVE,
      reviewedDigest: "sha256:abc",
    });
    expect(d.approve).toHaveBeenCalledWith("ap-1");
    expect(order).toEqual(["cp", "reliant"]);
  });

  it("steps up and retries once when control-plane asks for a step-up", async () => {
    const d = deps();
    d.decideCredentialRequest
      .mockRejectedValueOnce(reasoned(Code.FailedPrecondition, "step_up_required"))
      .mockResolvedValueOnce({});
    await decideSecretRequest(d, card, "ap-1", "approve");
    expect(d.withStepUp).toHaveBeenCalledTimes(1);
    expect(d.decideCredentialRequest).toHaveBeenCalledTimes(2);
    expect(d.approve).toHaveBeenCalledWith("ap-1");
  });

  it("still reconciles when the request was already decided elsewhere", async () => {
    const d = deps({
      decideCredentialRequest: vi.fn(async () => {
        throw reasoned(Code.FailedPrecondition, "credential_request_not_pending");
      }),
      withStepUp: vi.fn((write: () => Promise<unknown>) => write()),
    });
    await expect(decideSecretRequest(d, card, "ap-1", "approve")).resolves.toEqual({ notice: null });
    expect(d.approve).toHaveBeenCalledWith("ap-1");
  });

  it("says a stale request will be filed again, and leaves the card open", async () => {
    const d = deps({
      decideCredentialRequest: vi.fn(async () => {
        throw reasoned(Code.FailedPrecondition, "credential_request_stale");
      }),
      withStepUp: vi.fn((write: () => Promise<unknown>) => write()),
    });
    await expect(decideSecretRequest(d, card, "ap-1", "approve")).resolves.toEqual({ notice: STALE_REQUEST_NOTICE });
    // control-plane still holds it as pending: closing the card would be refused.
    expect(d.approve).not.toHaveBeenCalled();
  });

  it("surfaces reliant's still-pending refusal", async () => {
    const d = deps({
      approve: vi.fn(async () => {
        throw reasoned(Code.FailedPrecondition, "secret_request_still_pending", "the request is still pending");
      }),
    });
    await expect(decideSecretRequest(d, card, "ap-1", "approve")).rejects.toThrow("the request is still pending");
  });

  it("tells a non-admin they cannot decide, and never touches reliant", async () => {
    const d = deps({
      decideCredentialRequest: vi.fn(async () => {
        throw new ConnectError("not found", Code.NotFound);
      }),
      withStepUp: vi.fn((write: () => Promise<unknown>) => write()),
    });
    await expect(decideSecretRequest(d, card, "ap-1", "approve")).rejects.toThrow(NOT_ADMIN_MESSAGE);
    expect(d.approve).not.toHaveBeenCalled();
  });

  it("denies at control-plane without a step-up or digest, then denies in reliant", async () => {
    const d = deps();
    await decideSecretRequest(d, card, "ap-1", "deny");
    expect(d.withStepUp).not.toHaveBeenCalled();
    expect(d.decideCredentialRequest).toHaveBeenCalledWith({
      environmentId: "env-1",
      requestId: "req-1",
      decision: CredentialDecision.DENY,
      reviewedDigest: "",
    });
    expect(d.deny).toHaveBeenCalledWith("ap-1");
    expect(d.approve).not.toHaveBeenCalled();
  });
<<<<<<< HEAD

  describe("provide", () => {
    const provide = create(SecretRequestCardSchema, { ...card, kind: "provide" });

    it("sends the value only when approving a provide request", async () => {
      const d = deps();
      await decideSecretRequest(d, provide, "ap-1", "approve", "v@lue");
      expect(d.decideCredentialRequest).toHaveBeenCalledWith(expect.objectContaining({ value: "v@lue" }));
      expect(d.approve).toHaveBeenCalledWith("ap-1");
    });

    it("sends no value field when it is empty", async () => {
      const d = deps();
      await decideSecretRequest(d, provide, "ap-1", "approve", "");
      expect(d.decideCredentialRequest.mock.calls[0][0]).not.toHaveProperty("value");
    });

    it("refuses a value on deny or on another kind", async () => {
      const d = deps();
      await expect(decideSecretRequest(d, provide, "ap-1", "deny", "x")).rejects.toThrow(/only sent when approving a provide/);
      await expect(decideSecretRequest(d, card, "ap-1", "approve", "x")).rejects.toThrow(/only sent when approving a provide/);
      expect(d.decideCredentialRequest).not.toHaveBeenCalled();
    });

    it("refuses a value over 64 KiB of UTF-8", async () => {
      const d = deps();
      await expect(decideSecretRequest(d, provide, "ap-1", "approve", "é".repeat(32 * 1024 + 1))).rejects.toThrow(/64 KiB/);
      expect(d.decideCredentialRequest).not.toHaveBeenCalled();
    });

    it("says the secret has no value yet when approving with none is NOT_FOUND", async () => {
      const d = deps({
        decideCredentialRequest: vi.fn(async () => {
          throw new ConnectError("secret not found", Code.NotFound);
        }),
      });
      await expect(decideSecretRequest(d, provide, "ap-1", "approve")).rejects.toThrow(NO_VALUE_YET_MESSAGE);
      expect(d.approve).not.toHaveBeenCalled();
    });

    it("never echoes the value in an error", async () => {
      const d = deps({
        decideCredentialRequest: vi.fn(async () => {
          throw new ConnectError("bad value v@lue", Code.InvalidArgument);
        }),
      });
      const err = await decideSecretRequest(d, provide, "ap-1", "approve", "v@lue").catch((e: Error) => e);
      expect((err as Error).message).not.toContain("v@lue");
    });
  });
=======
>>>>>>> refs/remotes/origin/main
});
