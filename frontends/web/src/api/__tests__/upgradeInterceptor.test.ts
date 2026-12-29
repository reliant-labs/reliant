// @vitest-environment node
/**
 * The backend-signalled modals open on a REASON (lib/errorReasons.ts), read
 * from x-forge-error-reason or, until control-plane switches, x-reliant-reason
 * — and never on "any reason at all".
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

const openModal = vi.fn();
vi.mock("../../store/modalStore", () => ({
  useModalStore: {
    getState: () => ({ openModal }),
    subscribe: () => () => {},
  },
}));

const identity = vi.hoisted(() => ({ current: null as Record<string, unknown> | null }));
vi.mock("../../lib/auth/use-auth", () => ({ getAuthIdentity: () => identity.current }));

import type { DescMethod } from "@bufbuild/protobuf";
import { AccessTokenService } from "@/gen/controlplane/services/access_token/v1/access_token_pb";
import { BillingService } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { ChangesService } from "@/gen/controlplane/services/changes/v1/changes_pb";
import { DaemonService } from "@/gen/controlplane/services/daemon/v1/daemon_pb";
import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { DomainService } from "@/gen/controlplane/services/domain/v1/domain_pb";
import { LLMGatewayService } from "@/gen/controlplane/services/llm_gateway/v1/llm_gateway_pb";
import { ConnectionService } from "@/gen/reliant/v1/connection_pb";
import { ConnectorService } from "@/gen/reliant/v1/connector_pb";
import { ForgeService } from "@/gen/reliant/v1/forge_pb";
import { TokenService } from "@/gen/reliant/v1/token_pb";
import { __resetUpgradeModalGuardForTests, upgradeInterceptor } from "../upgradeInterceptor";

async function fail(error: unknown, method = "ResumeDaemon"): Promise<unknown> {
  const call = upgradeInterceptor(async () => {
    throw error;
  });
  try {
    await call({ stream: false, method: { name: method } } as never);
  } catch (thrown) {
    return thrown;
  }
  throw new Error("interceptor swallowed the error");
}

function withReason(header: string, reason: string, code: Code): ConnectError {
  return new ConnectError("refused", code, new Headers({ [header]: reason }));
}

describe("upgradeInterceptor", () => {
  beforeEach(() => {
    openModal.mockClear();
    __resetUpgradeModalGuardForTests();
  });

  it("opens the upgrade modal for an entitlement reason, with no upgrade URL", async () => {
    const err = withReason("x-forge-error-reason", "compute_budget_exhausted", Code.ResourceExhausted);
    expect(await fail(err)).toBe(err);
    await vi.waitFor(() =>
      expect(openModal).toHaveBeenCalledWith("upgrade-required", {
        reason: "compute_budget_exhausted",
        message: "refused",
        retry: expect.any(Function),
        retryLabel: "Start my machine",
      }),
    );
  });

  it("hands the modal a retry that re-issues the refused request", async () => {
    const next = vi.fn().mockRejectedValueOnce(
      withReason("x-forge-error-reason", "no_compute_subscription", Code.ResourceExhausted),
    );
    next.mockResolvedValueOnce({ message: "ok" });
    const req = { stream: false, method: { name: "CreateDaemon" } };
    await upgradeInterceptor(next)(req as never).catch(() => undefined);
    await vi.waitFor(() => expect(openModal).toHaveBeenCalled());
    const data = openModal.mock.calls[0][1] as { retry: () => Promise<unknown> };
    await expect(data.retry()).resolves.toEqual({ message: "ok" });
    expect(next).toHaveBeenLastCalledWith(req);
  });

  it("opens the one account prompt for billing_email_missing", async () => {
    await fail(withReason("x-forge-error-reason", "billing_email_missing", Code.InvalidArgument));
    await vi.waitFor(() =>
      expect(openModal).toHaveBeenCalledWith("upgrade-required", {
        reason: "billing_email_missing",
        message: "refused",
        retry: expect.any(Function),
      }),
    );
  });

  it("leaves billing_email_missing on a checkout intent to the checkout, which asks in place", async () => {
    await fail(
      withReason("x-forge-error-reason", "billing_email_missing", Code.InvalidArgument),
      "CreateCurrentUserComputeSubscriptionIntent",
    );
    await new Promise((r) => setTimeout(r, 0));
    expect(openModal).not.toHaveBeenCalled();
  });

  it("ignores the retired x-reliant-reason header", async () => {
    await fail(withReason("x-reliant-reason", "compute_budget_exhausted", Code.ResourceExhausted));
    await fail(withReason("x-reliant-reason", "billing_email_missing", Code.InvalidArgument));
    await new Promise((r) => setTimeout(r, 0));
    expect(openModal).not.toHaveBeenCalled();
  });

  it("leaves a ResourceExhausted with a non-entitlement reason (a coupon) alone", async () => {
    await fail(withReason("x-forge-error-reason", "coupon_exhausted", Code.ResourceExhausted));
    await fail(new ConnectError("rate limited", Code.ResourceExhausted));
    await new Promise((r) => setTimeout(r, 0));
    expect(openModal).not.toHaveBeenCalled();
  });
});

describe("upgradeInterceptor: account_required", () => {
  const guest = { id: "u1", email: null, isApiKey: false, provider: "supabase" };
  const refusal = () => withReason("x-forge-error-reason", "account_required", Code.FailedPrecondition);

  async function refuse(method: DescMethod, error: ConnectError = refusal()) {
    const call = upgradeInterceptor(async () => {
      throw error;
    });
    await expect(call({ stream: false, method } as never)).rejects.toBe(error);
  }
  /**
   * Nothing before this opened the prompt: a refusal that does is sent last, and
   * its text is the one shown. (One wrongly opened would hold the single-fire
   * guard and show its own.)
   */
  async function onlyTheNextOpens() {
    await vi.dynamicImportSettled();
    identity.current = guest;
    const last = new ConnectError("the last one", Code.FailedPrecondition, { "x-forge-error-reason": "account_required" });
    await vi.waitFor(async () => {
      await refuse(DeployService.method.promote, last);
      expect(openModal).toHaveBeenCalled();
    });
    expect(openModal.mock.calls).toEqual([["upgrade-required", { reason: "account_required", message: "the last one" }]]);
  }

  beforeEach(() => {
    openModal.mockClear();
    __resetUpgradeModalGuardForTests();
    identity.current = guest;
  });

  // Every rpc a page calls on a person's press that the rule can refuse.
  it.each([
    DeployService.method.setEnvironmentRunState,
    DeployService.method.scale,
    DeployService.method.ensureEnvironment,
    DeployService.method.restoreManagedDatabase,
    DomainService.method.createDomain,
    DomainService.method.createDomainBinding,
    ChangesService.method.launchChange,
    ChangesService.method.rampChange,
    ChangesService.method.rollOutChange,
    ChangesService.method.setChangePreview,
    AccessTokenService.method.createToken,
    AccessTokenService.method.createMyToken,
    LLMGatewayService.method.createLLMKey,
    LLMGatewayService.method.rotateLLMKey,
    TokenService.method.createToken,
    TokenService.method.updateToken,
    ConnectorService.method.createConnector,
    ConnectorService.method.authorizeClient,
    ConnectionService.method.createReliantTokenConnection,
  ])("opens the prompt for $parent.name.$name, with nothing to send again", async (method) => {
    await refuse(method);
    await vi.waitFor(() =>
      expect(openModal).toHaveBeenCalledWith("upgrade-required", { reason: "account_required", message: "refused" }),
    );
  });

  it("leaves a deploy plan alone: it is a read, and runs again when the window gets focus", async () => {
    await refuse(ForgeService.method.planDeploy);
    await onlyTheNextOpens();
  });

  it.each([DaemonService.method.createDaemon, BillingService.method.redeemCoupon])(
    "leaves $name to the page, which asks in place",
    async (method) => {
      await refuse(method);
      await onlyTheNextOpens();
    },
  );

  it.each([
    ["has an email", { ...guest, email: "a@example.test" }],
    ["signs in with forge, which links none", { ...guest, provider: "forge" }],
    ["is an API key", { ...guest, isApiKey: true }],
    ["is signed out", null],
  ])("does not open for a session that %s", async (_name, session) => {
    identity.current = session;
    await refuse(DeployService.method.promote);
    await onlyTheNextOpens();
  });

  it("does not open for another refusal, or the same reason under another code", async () => {
    await refuse(DeployService.method.promote, new ConnectError("no", Code.FailedPrecondition));
    await refuse(DeployService.method.promote, withReason("x-forge-error-reason", "account_required", Code.PermissionDenied));
    await onlyTheNextOpens();
  });
});
