// Copyright (c) 2026 Reliant Labs
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  ListPushDevicesResponseSchema,
  PushDeviceSchema,
  PushOutcome,
  RegisterPushDeviceResponseSchema,
  RemovePushDeviceResponseSchema,
  SendTestPushResponseSchema,
} from "@/gen/reliant/v1/push_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

const m = vi.hoisted(() => ({
  support: "yes" as string,
  record: null as { userId: string; deviceId: string } | null,
  listeners: new Set<() => void>(),
  subscribe: vi.fn(),
  release: vi.fn(async () => {}),
  success: vi.fn(),
  error: vi.fn(),
}));

vi.mock("@/lib/pushDevice", () => ({
  pushSupport: () => m.support,
  readPushRecord: () => m.record,
  writePushRecord: (record: typeof m.record) => {
    m.record = record;
    m.listeners.forEach((listener) => listener());
  },
  subscribePushRecord: (listener: () => void) => {
    m.listeners.add(listener);
    return () => m.listeners.delete(listener);
  },
  subscribeThisBrowser: m.subscribe,
  releaseThisDevice: m.release,
  registrationRequest: () => ({ endpoint: "https://push.example/1", p256dh: "p", auth: "a", vapidPublicKey: "key", label: "Chrome on Android" }),
}));
vi.mock("@/lib/toast-manager", () => ({ toast: { success: m.success, error: m.error } }));
vi.mock("@/store/authStore", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "u-1" } }),
}));

import { PushDevices } from "../PushDevices";

const device = (id: string, label: string) => create(PushDeviceSchema, { id, label, createdAt: timestampFromDate(new Date()) });

let devices: ReturnType<typeof device>[];
let available: boolean;
let calls: string[];

function show(overrides: Parameters<typeof mockTransport>[0] = {}) {
  return renderWithTransport(<PushDevices />, {
    transport: mockTransport({
      "PushService.ListPushDevices": () => create(ListPushDevicesResponseSchema, { available, vapidPublicKey: "key", devices }),
      "PushService.RegisterPushDevice": () => {
        calls.push("register");
        const added = device("d-new", "Chrome on Android");
        devices = [added, ...devices];
        return create(RegisterPushDeviceResponseSchema, { device: added });
      },
      "PushService.RemovePushDevice": (req: unknown) => {
        const { deviceId } = req as { deviceId: string };
        calls.push(`remove ${deviceId}`);
        devices = devices.filter((d) => d.id !== deviceId);
        return create(RemovePushDeviceResponseSchema, {});
      },
      "PushService.SendTestPush": { response: create(SendTestPushResponseSchema, { outcome: PushOutcome.ACCEPTED }) },
      ...overrides,
    }),
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  Object.assign(m, { support: "yes", record: null });
  devices = [];
  available = true;
  calls = [];
  vi.stubGlobal("Notification", { permission: "granted" });
});
afterEach(() => {
  vi.unstubAllGlobals();
  setTransport(null);
});

const turnOn = () => screen.findByRole("button", { name: "Turn on for this device" });

describe("PushDevices", () => {
  it("asks for nothing until the button is pressed, then lists this device", async () => {
    m.subscribe.mockResolvedValue({});
    show();
    const button = await turnOn();
    expect(m.subscribe).not.toHaveBeenCalled();
    await userEvent.click(button);
    expect(m.subscribe).toHaveBeenCalledWith("key");
    expect(await screen.findByText("(this device)")).toBeInTheDocument();
    expect(m.record).toEqual({ userId: "u-1", deviceId: "d-new" });
    expect(screen.queryByRole("button", { name: "Turn on for this device" })).toBeNull();
  });

  it("says so when the person refuses, and registers nothing", async () => {
    m.subscribe.mockResolvedValue(null);
    show();
    await userEvent.click(await turnOn());
    expect(await screen.findByRole("status")).toHaveTextContent("did not give permission");
    expect(calls).toEqual([]);
  });

  it("does not stay subscribed when the server refuses", async () => {
    m.subscribe.mockResolvedValue({});
    show({ "PushService.RegisterPushDevice": { error: new ConnectError("20 devices", Code.ResourceExhausted) } });
    await userEvent.click(await turnOn());
    await waitFor(() => expect(m.error).toHaveBeenCalled());
    expect(m.release).toHaveBeenCalled();
    expect(m.record).toBeNull();
  });

  it("says why when this browser cannot be set up yet, and lets the person try again", async () => {
    const notYet = new Error("could not be removed yet");
    m.subscribe.mockRejectedValueOnce(notYet).mockResolvedValue({});
    show();
    await userEvent.click(await turnOn());
    await waitFor(() => expect(m.error).toHaveBeenCalledWith(notYet));
    expect(calls).toEqual([]);
    await userEvent.click(await turnOn());
    expect(await screen.findByText("(this device)")).toBeInTheDocument();
  });

  it("turns this device off here and on the server; another device only on the server", async () => {
    devices = [device("d-1", "Safari on Mac"), device("d-2", "Reliant on iPhone")];
    m.record = { userId: "u-1", deviceId: "d-1" };
    show();
    await userEvent.click(await screen.findByRole("button", { name: "Remove Reliant on iPhone" }));
    await waitFor(() => expect(screen.queryByText("Reliant on iPhone")).toBeNull());
    expect(m.release).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Turn off for this device" }));
    await waitFor(() => expect(m.release).toHaveBeenCalled());
    expect(calls).toEqual(["remove d-2", "remove d-1"]);
  });

  it.each([
    ["it was removed from elsewhere", { userId: "u-1", deviceId: "d-gone" }],
    ["it is another person's", { userId: "u-2", deviceId: "d-1" }],
  ])("is off here when %s", async (_, record) => {
    devices = [device("d-1", "Safari on Mac")];
    m.record = record;
    show();
    expect(await turnOn()).toBeInTheDocument();
    expect(screen.queryByText("(this device)")).toBeNull();
  });

  it.each([
    [PushOutcome.ACCEPTED, "success", "Test sent to Safari on Mac"],
    [PushOutcome.GONE, "error", "was removed"],
    [PushOutcome.FAILED, "error", "could not be sent"],
  ] as const)("says what became of a test (%s)", async (outcome, kind, text) => {
    devices = [device("d-1", "Safari on Mac")];
    show({ "PushService.SendTestPush": { response: create(SendTestPushResponseSchema, { outcome }) } });
    await userEvent.click(await screen.findByRole("button", { name: "Send test to Safari on Mac" }));
    await waitFor(() => expect(m[kind]).toHaveBeenCalledWith(expect.stringContaining(text)));
  });

  it("offers the Home Screen steps on an iPhone", async () => {
    m.support = "install";
    show();
    await userEvent.click(await screen.findByRole("button", { name: "Show the steps" }));
    expect(await screen.findByText("Choose Add to Home Screen")).toBeInTheDocument();
  });

  it.each([
    ["the server has no key", () => void (available = false), /not set up on this server/],
    ["the browser blocks them", () => void vi.stubGlobal("Notification", { permission: "denied" }), /blocked in this browser/],
    ["the browser has none", () => void (m.support = "no"), /does not support/],
    ["this is the desktop app", () => void (m.support = "desktop"), /shows its own notifications/],
  ])("offers no button when %s", async (_, arrange, text) => {
    arrange();
    show();
    expect(await screen.findByText(text)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Turn on for this device" })).toBeNull();
  });

  it("offers a retry when the list cannot be read", async () => {
    show({ "PushService.ListPushDevices": { error: new ConnectError("down", Code.Internal) } });
    expect(await screen.findByRole("button", { name: "Try again" })).toBeInTheDocument();
  });
});
