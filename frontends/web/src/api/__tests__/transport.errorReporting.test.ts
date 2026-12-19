/**
 * Which RPC failures the transport reports (lib/errorReporting), run through
 * the real interceptor chain. Each case is a prod Sentry issue (2026-10-07/08)
 * that was reported as a crash but was not a defect in the request that failed.
 */

import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import type { Interceptor } from "@connectrpc/connect";
import * as wire from "@bufbuild/protobuf/wire";

const reporting = vi.hoisted(() => ({
  reportError: vi.fn(),
  reportFailure: vi.fn(),
}));
vi.mock("@/lib/errorReporting", () => reporting);

vi.mock("@/lib/logger", () => ({
  logger: { info: vi.fn(), warn: vi.fn(), error: vi.fn(), debug: vi.fn() },
}));

type Next = Parameters<Interceptor>[0];
type Req = Parameters<Next>[0];

async function chainFailingWith(failure: (req: Req) => unknown) {
  const { buildInterceptors } = await import("../transport");
  const wire = (async (req: Req) => {
    throw failure(req);
  }) as unknown as Next;
  const run = buildInterceptors({ withAuth: false }).reduceRight<Next>(
    (next, interceptor) => interceptor(next),
    wire,
  );
  return (service: string, method: string, signal = new AbortController().signal) =>
    run({
      stream: false,
      service: { typeName: service },
      method: { name: method },
      header: new Headers(),
      signal,
      message: {},
    } as unknown as Req);
}

// The file's first import of transport.ts is cold: it transforms and
// evaluates the whole interceptor graph, ~7.5s on a fresh checkout and over
// 10s on a loaded runner, where it timed out whichever test came first
// (reliant#4538's check). Paid here, under a hook budget of its own, every
// test's import after vi.resetModules is warm and no verdict depends on load.
beforeAll(async () => {
  await import("../transport");
}, 60_000);

beforeEach(() => {
  vi.resetModules();
  vi.clearAllMocks();
});

describe("an anonymous account asked for a cloud machine", () => {
  it("is not reported as an error", async () => {
    const call = await chainFailingWith(
      () =>
        new ConnectError(
          "sign in with an email account to start a cloud machine",
          Code.FailedPrecondition,
          new Headers({ "x-forge-error-reason": "account_required" }),
        ),
    );
    await expect(call("controlplane.v1.DaemonService", "CreateDaemon")).rejects.toMatchObject({
      code: Code.FailedPrecondition,
    });
    expect(reporting.reportError).not.toHaveBeenCalled();
  });
});

describe("a request its owner aborted (ELECTRON-8X, ELECTRON-74)", () => {
  it("does not report the timeout error connect aborts a request with", async () => {
    const controller = new AbortController();
    const timeout = new ConnectError("ListProcesses timed out after 10000ms", Code.DeadlineExceeded);
    const call = await chainFailingWith((req) => {
      controller.abort(timeout);
      return req.signal.reason;
    });
    // The chain's outermost stage normalizes it into the runtime's typed
    // error: still a ConnectError with the same code, wrapping the original.
    const error = await call("reliant.v1.PackageCommandsService", "ListProcesses", controller.signal).catch(
      (e: unknown) => e,
    );
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.DeadlineExceeded);
    expect((error as ConnectError).cause).toBe(timeout);
    expect(reporting.reportError).not.toHaveBeenCalled();
  });

  it("does not report connect-web's bare 'missing request message' string, and surfaces a ConnectError", async () => {
    const controller = new AbortController();
    const call = await chainFailingWith(() => {
      controller.abort();
      return "missing request message";
    });
    const error = await call("reliant.v1.StreamingService", "StreamUserUpdates", controller.signal).catch(
      (e: unknown) => e,
    );
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.Canceled);
    expect(reporting.reportError).not.toHaveBeenCalled();
  });
});

describe("an app older than the server (ELECTRON-B3)", () => {
  afterEach(async () => {
    const { useModalStore } = await import("../../store/modalStore");
    useModalStore.getState().closeModal();
  });

  it("prompts to update instead of reporting a crash", async () => {
    // What connect-web throws for a route the server does not serve: the
    // api-server's mux answered "404 page not found" as text/plain.
    const call = await chainFailingWith(() => new ConnectError("HTTP 404", Code.Unimplemented));
    await expect(call("reliant.v1.ChatService", "CreateChat")).rejects.toMatchObject({
      code: Code.Unimplemented,
    });

    expect(reporting.reportError).not.toHaveBeenCalled();
    expect(reporting.reportFailure).toHaveBeenCalledWith(
      "version-skew: reliant.v1.ChatService/CreateChat is not served",
      expect.objectContaining({ grpc_method: "CreateChat" }),
    );
    const { useModalStore } = await import("../../store/modalStore");
    await vi.waitFor(() => expect(useModalStore.getState().activeModal).toBe("app-out-of-date"));
  });

  it("does not treat another backend's Unimplemented as this app being old", async () => {
    // The control plane answers Unimplemented when IT predates a service; the
    // forge surfaces render that as "not configured".
    const call = await chainFailingWith(() => new ConnectError("HTTP 404", Code.Unimplemented));
    await expect(call("controlplane.v1.DeployService", "GetLiveView")).rejects.toBeInstanceOf(ConnectError);
    expect(reporting.reportFailure).not.toHaveBeenCalledWith(
      expect.stringContaining("version-skew"),
      expect.anything(),
    );
  });
});

describe("the server requires a newer build (upgrade_required)", () => {
  afterEach(async () => {
    const { useModalStore } = await import("../../store/modalStore");
    // The forced prompt refuses closeModal by design; tests reset it directly.
    useModalStore.setState({ activeModal: null, data: undefined });
  });

  function refusal(): ConnectError {
    const { BinaryWriter } = wire;
    const entry = (k: string, v: string) => new BinaryWriter().uint32(10).string(k).uint32(18).string(v).finish();
    const info = new BinaryWriter()
      .uint32(10).string("UPGRADE_REQUIRED")
      .uint32(18).string("reliantlabs.io")
      .uint32(26).bytes(entry("min_version", "1.9.0"))
      .uint32(26).bytes(entry("upgrade_url", "https://reliantlabs.io/download"))
      .finish();
    const err = new ConnectError(
      "this web (1.8.0) is older than the minimum this server supports (1.9.0); upgrade: reload",
      Code.FailedPrecondition,
      new Headers({ "x-forge-error-reason": "upgrade_required" }),
    );
    err.details.push({ type: "google.rpc.ErrorInfo", value: info });
    return err;
  }

  it("opens the forced prompt with the minimum the refusal names, and reports no crash", async () => {
    const call = await chainFailingWith(() => refusal());
    await expect(call("reliant.v1.ChatService", "ListChats")).rejects.toMatchObject({
      code: Code.FailedPrecondition,
    });

    expect(reporting.reportError).not.toHaveBeenCalled();
    const { useModalStore } = await import("../../store/modalStore");
    await vi.waitFor(() => expect(useModalStore.getState().activeModal).toBe("app-out-of-date"));
    expect(useModalStore.getState().data).toMatchObject({
      forced: true,
      minVersion: "1.9.0",
      upgradeUrl: "https://reliantlabs.io/download",
    });
  });

  it("replaces a modal that was already up, and nothing then closes or replaces it", async () => {
    const { useModalStore } = await import("../../store/modalStore");
    useModalStore.getState().openModal("api-key-setup", undefined);
    const call = await chainFailingWith(() => refusal());
    await call("reliant.v1.ChatService", "ListChats").catch(() => {});
    await vi.waitFor(() => expect(useModalStore.getState().activeModal).toBe("app-out-of-date"));

    useModalStore.getState().closeModal();
    useModalStore.getState().openModal("upgrade-required", { reason: "compute_budget_exhausted", message: "x" });
    expect(useModalStore.getState().activeModal).toBe("app-out-of-date");
  });
});

describe("provided secret failures through connect-web", () => {
  it.each(["internal", "unauthenticated"])("discards an echoed value from a %s response before logging or showing it", async (code) => {
    const { createConnectTransport } = await import("@connectrpc/connect-web");
    const { buildInterceptors } = await import("../transport");
    const { SecretStoreService } = await import("@/gen/controlplane/services/secret_store/v1/secret_store_pb");
    const { SecretRequestCardSchema } = await import("@/gen/reliant/v1/approval_pb");
    const { create } = await import("@bufbuild/protobuf");
    const { decideSecretRequest, VALUE_REJECTED_MESSAGE } = await import("@/services/secretRequests");
    const { logger } = await import("@/lib/logger");
    const secret = "echoed-private-value";
    const client = createClient(SecretStoreService, createConnectTransport({
      baseUrl: "https://api.test",
      interceptors: buildInterceptors({ withAuth: false, backend: "control-plane" }),
      fetch: vi.fn(async () => new Response(JSON.stringify({
        code,
        message: `rejected ${secret}`,
        details: [{ type: "test.Echo", value: btoa(secret) }],
      }), {
        status: code === "internal" ? 500 : 401,
        headers: { "Content-Type": "application/json", "x-forge-error-reason": secret, "x-echo": secret },
      })),
    }));
    const error = await decideSecretRequest({
      decideCredentialRequest: (req) => client.decideCredentialRequest(req),
      withStepUp: (write) => write(),
      approve: vi.fn(),
      deny: vi.fn(),
    }, create(SecretRequestCardSchema, { kind: "provide" }), "approval", "approve", secret).catch((e: unknown) => e);
    expect(error).toMatchObject({ message: VALUE_REJECTED_MESSAGE });
    if (code === "internal") {
      expect(logger.error).toHaveBeenCalled();
      expect(reporting.reportError).toHaveBeenCalled();
    } else {
      expect(logger.debug).toHaveBeenCalled();
      expect(reporting.reportError).not.toHaveBeenCalled();
    }

    // Inspect non-enumerable Error fields too (especially cause and stack),
    // not just the message the card displays or JSON.stringify(Error).
    const seen = new Set<object>();
    function assertSafe(value: unknown): void {
      if (typeof value === "string") {
        expect(value).not.toContain(secret);
        expect(value).not.toContain(btoa(secret));
      } else if (value && typeof value === "object" && !seen.has(value)) {
        seen.add(value);
        if (value instanceof Headers) value.forEach(assertSafe);
        for (const key of Object.getOwnPropertyNames(value)) {
          assertSafe((value as Record<string, unknown>)[key]);
        }
      }
    }
    assertSafe(error);
    for (const log of Object.values(logger)) assertSafe(vi.mocked(log).mock.calls);
    for (const report of Object.values(reporting)) assertSafe(report.mock.calls);
  });

  it.each(["step_up_required", "credential_request_stale", "credential_request_not_pending"])("preserves the safe %s reason", async (reason) => {
    const { buildInterceptors } = await import("../transport");
    const wire = (async () => {
      throw new ConnectError("echoed-private-value", Code.FailedPrecondition, {
        "x-forge-error-reason": reason,
      }, [], new Error("echoed-private-value"));
    }) as unknown as Next;
    const run = buildInterceptors({ withAuth: false, backend: "control-plane" }).reduceRight<Next>((next, i) => i(next), wire);
    await expect(run({
      stream: false,
      service: { typeName: "controlplane.v1.SecretStoreService" },
      method: { name: "DecideCredentialRequest" },
      header: new Headers(),
      signal: new AbortController().signal,
      message: { value: "echoed-private-value" },
    } as unknown as Req)).rejects.toMatchObject({ reason, code: Code.FailedPrecondition });
  });
});

describe("ELECTRON-74 end to end through connect-web", () => {
  // The real sequence: the stream's owner aborts (a reconnect superseded it)
  // while an earlier interceptor is still awaiting the auth token. connect
  // closes the request iterable on abort, and its fetch layer then finds it
  // empty and throws the STRING "missing request message".
  it("an aborted stream start is a cancellation, not a crash", async () => {
    const { createConnectTransport } = await import("@connectrpc/connect-web");
    const { buildInterceptors } = await import("../transport");
    const { StreamingService } = await import("../../gen/reliant/v1/streaming_pb");

    let releaseToken!: () => void;
    const tokenGate = new Promise<void>((resolve) => (releaseToken = resolve));
    const slowAuth: Interceptor = (next) => async (req) => {
      await tokenGate;
      return next(req);
    };
    const fetchSpy = vi.fn();
    const transport = createConnectTransport({
      baseUrl: "https://api.test",
      fetch: fetchSpy as unknown as typeof fetch,
      interceptors: [slowAuth, ...buildInterceptors({ withAuth: false })],
    });
    const client = createClient(StreamingService, transport);

    const controller = new AbortController();
    const stream = client.streamUserUpdates({}, { signal: controller.signal });
    const consumed = (async () => {
      for await (const event of stream) void event;
    })().catch((e: unknown) => e);

    controller.abort();
    releaseToken();
    const error = await consumed;

    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.Canceled);
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(reporting.reportError).not.toHaveBeenCalled();
  });
});

describe("the network did not deliver the request (TypeError: Failed to fetch)", () => {
  it("is logged, not reported", async () => {
    const call = await chainFailingWith(() => new TypeError("Failed to fetch"));
    await expect(call("reliant.v1.ChatService", "ListChats")).rejects.toMatchObject({
      code: Code.Unavailable,
    });
    expect(reporting.reportError).not.toHaveBeenCalled();
  });
});

describe("deleting a setting that is already gone", () => {
  // Every startup deleted the retired `onboarding.current_step` key and logged
  // its NotFound as "[gRPC Client] Request failed" at error level.
  it("is a debug line, not an error log, and still reaches the caller", async () => {
    const call = await chainFailingWith(() => new ConnectError("setting not found", Code.NotFound));
    const { logger } = await import("@/lib/logger");
    await expect(call("reliant.v1.SettingsService", "DeleteSetting")).rejects.toMatchObject({
      code: Code.NotFound,
    });
    expect(logger.error).not.toHaveBeenCalled();
    expect(logger.debug).toHaveBeenCalledWith(
      "[gRPC Client] Delete target already absent",
      expect.objectContaining({ service: "reliant.v1.SettingsService", method: "DeleteSetting" }),
    );
    expect(reporting.reportError).not.toHaveBeenCalled();
  });

  it("leaves NotFound from any other rpc as it was", async () => {
    const call = await chainFailingWith(() => new ConnectError("setting not found", Code.NotFound));
    const { logger } = await import("@/lib/logger");
    await expect(call("reliant.v1.SettingsService", "UpdateSetting")).rejects.toBeInstanceOf(ConnectError);
    expect(logger.error).toHaveBeenCalledWith("[gRPC Client] Request failed:", expect.anything());
  });
});

describe("a 401 on a request sent with no token (signed-out page)", () => {
  it("is a debug line, not an error log, and still reaches the caller", async () => {
    const call = await chainFailingWith(() => new ConnectError("unauthenticated", Code.Unauthenticated));
    const { logger } = await import("@/lib/logger");
    await expect(call("controlplane.v1.OrganizationService", "ListMyOrganizations")).rejects.toMatchObject({
      code: Code.Unauthenticated,
    });
    expect(logger.error).not.toHaveBeenCalled();
    expect(reporting.reportError).not.toHaveBeenCalled();
  });

  it("is still an error log when the request carried a token", async () => {
    const { buildInterceptors } = await import("../transport");
    const wire = (async () => {
      throw new ConnectError("token rejected", Code.Unauthenticated);
    }) as unknown as Next;
    const run = buildInterceptors({ withAuth: false }).reduceRight<Next>((next, i) => i(next), wire);
    const header = new Headers({ Authorization: "Bearer abc" });
    await expect(
      run({
        stream: false,
        service: { typeName: "controlplane.v1.OrganizationService" },
        method: { name: "ListMyOrganizations" },
        header,
        signal: new AbortController().signal,
        message: {},
      } as unknown as Req),
    ).rejects.toBeInstanceOf(ConnectError);
    const { logger } = await import("@/lib/logger");
    expect(logger.error).toHaveBeenCalledWith("[gRPC Client] Request failed:", expect.anything());
  });
});

describe("what a caller holds after the transport decided", () => {
  // A caller's console.error of it must not be a second report
  // (lib/handledRpcFailures.ts): reported or not, it was decided once.
  it.each([
    ["an expected failure it did not report", () => new ConnectError("file not found: /w/a.md", Code.NotFound)],
    ["a failure it reported", () => new ConnectError("upstream connect error", Code.Unavailable)],
  ])("is marked decided: %s", async (_name, failure) => {
    const { isRpcFailureDecided } = await import("@/lib/handledRpcFailures");
    const call = await chainFailingWith(failure);
    const held = await call("reliant.v1.FileSystemService", "GetFilePreviewInfo").catch((e: unknown) => e);
    expect(held).toBeInstanceOf(ConnectError);
    expect(isRpcFailureDecided(held)).toBe(true);
  });

  // Prod d2ceb843 (reliant #2395): a preview on a machine without the
  // project is a FailedPrecondition the viewer renders with its way out. Not
  // a report, and the viewer's console.error of it stays out of the SDK.
  it("does not report a project that is not checked out on the chat's machine", async () => {
    const { isRpcFailureDecided } = await import("@/lib/handledRpcFailures");
    const call = await chainFailingWith(
      () =>
        new ConnectError(
          `"growth" isn't checked out on "cicd": switch to "default", which has it, or clone it onto "cicd" to browse its files`,
          Code.FailedPrecondition,
        ),
    );
    const held = await call("reliant.v1.FileSystemService", "GetFilePreviewInfo").catch((e: unknown) => e);
    expect((held as ConnectError).code).toBe(Code.FailedPrecondition);
    expect(reporting.reportError).not.toHaveBeenCalled();
    expect(reporting.reportFailure).not.toHaveBeenCalled();
    expect(isRpcFailureDecided(held)).toBe(true);
  });

  it("does not mark an Error the transport never saw", async () => {
    const { isRpcFailureDecided } = await import("@/lib/handledRpcFailures");
    expect(isRpcFailureDecided(new ConnectError("stream reset", Code.Internal))).toBe(false);
  });
});
