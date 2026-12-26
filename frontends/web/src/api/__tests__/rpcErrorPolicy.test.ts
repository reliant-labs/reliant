import { describe, expect, it } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import { classifyRpcFailure, isFetchNetworkFailure, isUnroutedProcedure } from "../rpcErrorPolicy";

const reliant = { serviceTypeName: "reliant.v1.ChatService", signalAborted: false };

describe("classifyRpcFailure", () => {
  it("calls anything after the request's own abort an abort, whatever was thrown", () => {
    expect(classifyRpcFailure("missing request message", { ...reliant, signalAborted: true })).toBe("aborted");
    expect(
      classifyRpcFailure(new ConnectError("boom", Code.Internal), { ...reliant, signalAborted: true }),
    ).toBe("aborted");
  });

  it("recognises the machine-wait signal only as Unavailable with the reason", () => {
    const waking = new Headers({ "x-forge-error-reason": "daemon_waking" });
    const waiting = new ConnectError("your machine is waking up: no daemon connected yet", Code.Unavailable, waking);
    expect(classifyRpcFailure(waiting, reliant)).toBe("machine-wait");
    // The same reason on a code the server should not have used stays visible.
    expect(classifyRpcFailure(new ConnectError("x", Code.Internal, waking), reliant)).toBe("report");
    // The old text without the reason is not a wait.
    expect(
      classifyRpcFailure(new ConnectError("your machine is waking up: no daemon connected yet", Code.Unavailable), reliant),
    ).toBe("report");
    expect(classifyRpcFailure(new ConnectError("upstream reset", Code.Unavailable), reliant)).toBe("report");
  });

  it("reads upgrade_required as the server requiring a newer build, never as an expected FailedPrecondition", () => {
    const refused = new ConnectError(
      "this web (1.8.0) is older than the minimum this server supports (1.9.0); upgrade: reload",
      Code.FailedPrecondition,
      new Headers({ "x-forge-error-reason": "upgrade_required" }),
    );
    expect(classifyRpcFailure(refused, reliant)).toBe("upgrade-required");
    // By reason, whatever the code.
    expect(
      classifyRpcFailure(
        new ConnectError("x", Code.Internal, new Headers({ "x-forge-error-reason": "upgrade_required" })),
        reliant,
      ),
    ).toBe("upgrade-required");
    // The message alone is not the signal.
    expect(classifyRpcFailure(new ConnectError(refused.rawMessage, Code.FailedPrecondition), reliant)).toBe("expected");
  });

  it("reads a connection dropped mid-request as the machine's state, only with its reason", () => {
    const text = "your machine's connection dropped before it answered";
    const dropped = new Headers({ "x-forge-error-reason": "daemon_interrupted" });
    expect(classifyRpcFailure(new ConnectError(text, Code.Unavailable, dropped), reliant)).toBe("machine-wait");
    expect(classifyRpcFailure(new ConnectError(text, Code.Unavailable), reliant)).toBe("report");
  });

  it("reads a worktree-recovery refusal as the machine busy for a moment, only with its reason", () => {
    const recovering = new Headers({ "x-forge-error-reason": "worktree_recovering" });
    const text = "daemon command exec.bg_list failed: workspace recovery finalization in progress; retry this operation";
    expect(classifyRpcFailure(new ConnectError(text, Code.Unavailable, recovering), reliant)).toBe("machine-busy");
    // It is not a machine that is connecting: the daemon-wait UI must not claim it.
    expect(classifyRpcFailure(new ConnectError(text, Code.Unavailable, recovering), reliant)).not.toBe("machine-wait");
    // The same reason on Internal, or the text without the reason, still reports.
    expect(classifyRpcFailure(new ConnectError(text, Code.Internal, recovering), reliant)).toBe("report");
    expect(classifyRpcFailure(new ConnectError(text, Code.Unavailable), reliant)).toBe("report");
  });

  it("reads a bare 404 from the reliant API as this app being out of date", () => {
    const unrouted = new ConnectError("HTTP 404", Code.Unimplemented);
    expect(isUnroutedProcedure(unrouted)).toBe(true);
    expect(classifyRpcFailure(unrouted, reliant)).toBe("version-skew");
    // A handler that deliberately answered Unimplemented is not skew.
    const handler = new ConnectError("reliant.v1.ChatService.Foo is not implemented", Code.Unimplemented);
    expect(classifyRpcFailure(handler, reliant)).toBe("report");
    // Nor is another backend's 404.
    expect(
      classifyRpcFailure(unrouted, { serviceTypeName: "controlplane.v1.DeployService", signalAborted: false }),
    ).toBe("report");
  });

  it("treats Unimplemented from the probed ProviderAccountService as expected, not skew or a report", () => {
    const probed = { serviceTypeName: "reliant.v1.ProviderAccountService", signalAborted: false };
    // App newer than server: the route is not mounted yet.
    expect(classifyRpcFailure(new ConnectError("HTTP 404", Code.Unimplemented), probed)).toBe("expected");
    // Server mounted forge's scaffold stub (Unimplemented on the wire).
    expect(classifyRpcFailure(new ConnectError("handler not yet implemented", Code.Unimplemented), probed)).toBe(
      "expected",
    );
    // Other services still report, and a real failure on the probed service still reports.
    expect(classifyRpcFailure(new ConnectError("nope", Code.Unimplemented), reliant)).toBe("report");
    expect(classifyRpcFailure(new ConnectError("boom", Code.Internal), probed)).toBe("report");
  });

  it("treats Unimplemented as expected only on a read its caller marked optional", () => {
    const waits = { serviceTypeName: "reliant.v1.WaitService", methodName: "ListWaits", signalAborted: false };
    const refused = new ConnectError("ListWaits is not available yet", Code.Unimplemented);
    expect(classifyRpcFailure(refused, { ...waits, optionalRead: true })).toBe("expected");
    // An older server that does not route it: absent too, not an app to update.
    expect(classifyRpcFailure(new ConnectError("HTTP 404", Code.Unimplemented), { ...waits, optionalRead: true })).toBe("expected");
    // Unmarked, the same refusal is a defect; and a marked read's other failures still report.
    expect(classifyRpcFailure(refused, waits)).toBe("report");
    expect(classifyRpcFailure(new ConnectError("boom", Code.Internal), { ...waits, optionalRead: true })).toBe("report");
  });

  it("treats a control plane without the tests or vulnerability stores as a state, not a report", () => {
    // reliant-web 49ea1812 / fb613140: the pages render these as "not configured".
    const tests = { serviceTypeName: "controlplane.v1.TestsService", methodName: "GetTestSummary", signalAborted: false };
    const vulns = { serviceTypeName: "controlplane.v1.VulnerabilityService", methodName: "GetVulnerabilitySummary", signalAborted: false };
    expect(classifyRpcFailure(new ConnectError("test runs are not configured on this deployment", Code.Unimplemented), tests)).toBe("expected");
    expect(
      classifyRpcFailure(new ConnectError("vulnerability findings are not configured on this deployment", Code.Unimplemented), vulns),
    ).toBe("expected");
    // A control plane older than the service: unrouted, still not a report.
    expect(classifyRpcFailure(new ConnectError("HTTP 404", Code.Unimplemented), tests)).toBe("expected");
    // A real failure of either still reports, as does Unimplemented elsewhere on the control plane.
    expect(classifyRpcFailure(new ConnectError("boom", Code.Internal), tests)).toBe("report");
    expect(classifyRpcFailure(new ConnectError("boom", Code.Unavailable), vulns)).toBe("report");
    expect(
      classifyRpcFailure(new ConnectError("nope", Code.Unimplemented), { serviceTypeName: "controlplane.v1.DeployService", signalAborted: false }),
    ).toBe("report");
  });

  it("treats Unimplemented from the chat's attached-projects and machine-preview rpcs as expected: an older server, not skew", () => {
    const unrouted = new ConnectError("HTTP 404", Code.Unimplemented);
    for (const methodName of ["ListChatProjects", "AttachProjectToChat", "DetachProjectFromChat", "GetNewChatMachine"]) {
      expect(classifyRpcFailure(unrouted, { serviceTypeName: "reliant.v1.ChatService", methodName, signalAborted: false })).toBe(
        "expected",
      );
    }
    // Every other ChatService route a server does not serve is still skew.
    expect(
      classifyRpcFailure(unrouted, { serviceTypeName: "reliant.v1.ChatService", methodName: "CreateChat", signalAborted: false }),
    ).toBe("version-skew");
  });

  it("reads the server's DeadlineExceeded as a deadline, not a report", () => {
    // 2026-10-10: a saturated cloud machine answered file-tree polls after
    // the rpc deadline; each one was an exception.
    const busy = new ConnectError("the machine did not answer in time", Code.DeadlineExceeded);
    expect(classifyRpcFailure(busy, reliant)).toBe("deadline");
    // The transport's own deadline aborts the request first: still an abort.
    expect(classifyRpcFailure(busy, { ...reliant, signalAborted: true })).toBe("aborted");
  });

  it("keeps the expected-code list and reports the rest", () => {
    expect(classifyRpcFailure(new ConnectError("x", Code.NotFound), reliant)).toBe("expected");
    expect(classifyRpcFailure(new ConnectError("x", Code.Internal), reliant)).toBe("report");
    expect(classifyRpcFailure(new Error("x"), reliant)).toBe("report");
  });

  it("reads NotFound from DeleteSetting as already absent, and only there", () => {
    const deleteSetting = {
      serviceTypeName: "reliant.v1.SettingsService",
      methodName: "DeleteSetting",
      signalAborted: false,
    };
    const notFound = new ConnectError("setting not found", Code.NotFound);
    expect(classifyRpcFailure(notFound, deleteSetting)).toBe("already-absent");
    // A read of the same service finding nothing is still just expected.
    expect(classifyRpcFailure(notFound, { ...deleteSetting, methodName: "GetSetting" })).toBe("expected");
    // A real failure of the delete still reports.
    expect(classifyRpcFailure(new ConnectError("boom", Code.Internal), deleteSetting)).toBe("report");
    // An aborted delete is an abort.
    expect(classifyRpcFailure(notFound, { ...deleteSetting, signalAborted: true })).toBe("aborted");
  });
});

describe("forge_api_disabled", () => {
  // The API server's operator turned the forge API off: ForgeService is
  // mounted and answers FailedPrecondition with this reason. It used to be
  // unmounted, and its 404 was read as this app being out of date.
  it("is an expected answer, not a report and not version skew", () => {
    const disabled = new ConnectError(
      "the forge API is disabled in this deployment (RELIANT_DISABLE_FORGE_API)",
      Code.FailedPrecondition,
      new Headers({ "x-forge-error-reason": "forge_api_disabled" }),
    );
    expect(
      classifyRpcFailure(disabled, { serviceTypeName: "reliant.v1.ForgeService", signalAborted: false }),
    ).toBe("expected");
  });
});

describe("account_required", () => {
  const accountRequired = new ConnectError(
    "sign in with an email account to start a cloud machine",
    Code.FailedPrecondition,
    new Headers({ "x-forge-error-reason": "account_required" }),
  );

  it("is a state the UI renders, not a report", () => {
    expect(classifyRpcFailure(accountRequired, reliant)).toBe("account-required");
    expect(
      classifyRpcFailure(accountRequired, { serviceTypeName: "controlplane.v1.DaemonService", signalAborted: false }),
    ).toBe("account-required");
  });

  it("is keyed on the reason, so a re-tuned status code still is not reported", () => {
    const internal = new ConnectError("x", Code.Internal, new Headers({ "x-forge-error-reason": "account_required" }));
    expect(classifyRpcFailure(internal, reliant)).toBe("account-required");
  });
});

describe("fetch rejected before any server answered", () => {
  it("is the user's network, in each browser's words", () => {
    for (const message of [
      "Failed to fetch",
      "Failed to fetch (dash.reliantlabs.io)",
      "NetworkError when attempting to fetch resource.",
      "Load failed",
    ]) {
      expect(isFetchNetworkFailure(new TypeError(message))).toBe(true);
      expect(classifyRpcFailure(new TypeError(message), reliant)).toBe("network");
    }
  });

  it("does not excuse a TypeError an interceptor's own bug throws", () => {
    const bug = new TypeError("Cannot read properties of undefined (reading 'headers')");
    expect(isFetchNetworkFailure(bug)).toBe(false);
    expect(classifyRpcFailure(bug, reliant)).toBe("report");
    // Nor the message on anything but fetch's TypeError.
    expect(classifyRpcFailure(new Error("Failed to fetch"), reliant)).toBe("report");
  });
});
