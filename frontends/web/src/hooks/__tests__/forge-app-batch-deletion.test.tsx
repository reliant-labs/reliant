// Copyright (c) 2026 Reliant Labs

/**
 * useAppBatchDeletionFlow over the real generated DeployService client on a
 * mock transport: one Begin naming every app, Complete with the batch it
 * returned, then the caller's deletions; Unimplemented hands the apps back to
 * the per-app flow, and a refusal of the whole batch is reported once.
 */

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "http://127.0.0.1:8090",
  hasControlPlane: true,
}));

import { useAppBatchDeletionFlow, useScheduleAppDeletionInBatch } from "../forge-app-deletion-queries";

const begin = vi.fn();
const complete = vi.fn();
const schedule = vi.fn();
const ts = (ms: number) => timestampFromDate(new Date(ms));

function wrapper({ children }: { children: ReactNode }) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

function renderFlow(projects: string[]) {
  const onVerified = vi.fn(async () => {});
  const onUnsupported = vi.fn();
  const onRefused = vi.fn();
  const hook = renderHook(
    () => ({
      flow: useAppBatchDeletionFlow(projects, { onVerified, onUnsupported, onRefused }),
      schedule: useScheduleAppDeletionInBatch(),
    }),
    { wrapper },
  );
  return { hook, onVerified, onUnsupported, onRefused };
}

/** Open the flow and ask for its code. */
async function openAndSend(hook: ReturnType<typeof renderFlow>["hook"]) {
  act(() => hook.result.current.flow.proceed());
  await waitFor(() => expect(hook.result.current.flow.state.phase).toBe("intro"));
  act(() => hook.result.current.flow.send());
}

beforeEach(() => {
  vi.clearAllMocks();
  setTransport(
    mockTransport({
      "controlplane.v1.DeployService/BeginAppsStepUp": (req: unknown) => begin(req),
      "controlplane.v1.DeployService/CompleteAppsStepUp": (req: unknown) => complete(req),
      "controlplane.v1.DeployService/ScheduleAppDeletion": (req: unknown) => schedule(req),
    }),
  );
  begin.mockImplementation(async (req: { projects: string[] }) => ({
    batchId: "asub_1",
    sentTo: "j***@acme.dev",
    expiresAt: ts(Date.now() + 10 * 60_000),
    projects: req.projects,
  }));
  complete.mockResolvedValue({ validUntil: ts(Date.now() + 15 * 60_000), projects: ["shop", "blog"] });
  schedule.mockResolvedValue({});
});

afterEach(() => setTransport(null));

describe("useAppBatchDeletionFlow", () => {
  it("asks one code naming every app, redeems it for that batch, then hands the batch to the deletions", async () => {
    const { hook, onVerified } = renderFlow(["shop", "blog"]);
    await openAndSend(hook);
    await waitFor(() => expect(hook.result.current.flow.state.phase).toBe("entering"));
    expect(begin).toHaveBeenCalledTimes(1);
    expect(begin.mock.calls[0][0]).toMatchObject({ projects: ["shop", "blog"] });
    expect(hook.result.current.flow.batchId).toBe("asub_1");

    act(() => hook.result.current.flow.submit("ABCDE-23456"));
    await waitFor(() => expect(onVerified).toHaveBeenCalledWith("asub_1"));
    expect(complete.mock.calls[0][0]).toMatchObject({ batchId: "asub_1", code: "ABCDE-23456" });
    await waitFor(() => expect(hook.result.current.flow.state.phase).toBe("closed"));

    await act(() => hook.result.current.schedule("shop", "asub_1"));
    expect(schedule.mock.calls[0][0]).toMatchObject({ project: "shop", batchId: "asub_1" });
  });

  it("hands the apps back when the control plane has no batch step-up", async () => {
    begin.mockRejectedValue(new ConnectError("batch app step-ups are not configured", Code.Unimplemented));
    const { hook, onUnsupported, onRefused } = renderFlow(["shop", "blog"]);
    await openAndSend(hook);
    await waitFor(() => expect(onUnsupported).toHaveBeenCalledTimes(1));
    expect(onRefused).not.toHaveBeenCalled();
    expect(hook.result.current.flow.state.phase).toBe("closed");
  });

  it.each([
    ["an app that is not the org's", new ConnectError("app theirs", Code.NotFound)],
    ["a caller who is not an admin", new ConnectError("deleting an app needs an org owner or admin", Code.PermissionDenied)],
  ])("reports a whole batch refused for %s, sending nothing more", async (_name, err) => {
    begin.mockRejectedValue(err);
    const { hook, onRefused, onUnsupported } = renderFlow(["shop", "theirs"]);
    await openAndSend(hook);
    await waitFor(() => expect(onRefused).toHaveBeenCalledWith(err));
    expect(onUnsupported).not.toHaveBeenCalled();
    expect(begin).toHaveBeenCalledTimes(1);
  });

  it("counts a wrong code against the batch's code and keeps the batch", async () => {
    complete.mockRejectedValueOnce(new ConnectError("the step-up code is not valid", Code.PermissionDenied));
    const { hook, onVerified } = renderFlow(["shop", "blog"]);
    await openAndSend(hook);
    await waitFor(() => expect(hook.result.current.flow.state.phase).toBe("entering"));
    act(() => hook.result.current.flow.submit("WRONG-23456"));
    await waitFor(() => {
      const { state } = hook.result.current.flow;
      expect(state.phase === "entering" && state.notice).toBe("invalid");
    });
    expect(onVerified).not.toHaveBeenCalled();
    act(() => hook.result.current.flow.submit("ABCDE-23456"));
    await waitFor(() => expect(onVerified).toHaveBeenCalledWith("asub_1"));
  });
});
