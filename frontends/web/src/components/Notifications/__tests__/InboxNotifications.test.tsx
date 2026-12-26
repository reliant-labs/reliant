// Copyright (c) 2026 Reliant Labs
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  GetNotificationSettingsResponseSchema,
  NotificationChannel,
  NotificationChannelStateSchema,
  NotificationDelivery,
  NotificationOutcome,
  NotificationProblem,
  SendTestNotificationResponseSchema,
  UpdateNotificationSettingsResponseSchema,
  type NotificationSettings,
} from "@/gen/reliant/v1/notification_pb";
import { ListPushDevicesResponseSchema, PushDeviceSchema } from "@/gen/reliant/v1/push_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

const m = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: { success: m.success, error: m.error } }));
vi.mock("@/lib/orgScope", async (original) => ({
  ...(await original<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => ({ ready: true, orgId: "org-1", error: null, retry: () => {} }),
}));
vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<typeof import("@tanstack/react-router")>()),
  Link: ({ to, children }: { to: string; children: ReactNode }) => <a href={to}>{children}</a>,
}));
// Its own tests are in Push/__tests__.
vi.mock("../../Push/PushDevices", () => ({ PushDevices: () => <div>devices</div> }));

import { InboxNotifications, minuteOf, timeOf } from "../InboxNotifications";

type State = MessageInitShape<typeof NotificationChannelStateSchema>;

const settings = (channel: NotificationChannel, over: object = {}) => ({
  channel,
  enabled: false,
  blocked: NotificationDelivery.NOW,
  needsYou: NotificationDelivery.DIGEST,
  automations: NotificationDelivery.DIGEST,
  notices: NotificationDelivery.OFF,
  quietHoursEnabled: true,
  quietStartMinute: 1320,
  quietEndMinute: 480,
  digestMinute: 540,
  ...over,
});
const mine = { id: "conn-1", name: "Work", accountLabel: "Acme" };

let slack: State;
let push: State | undefined;
let sending: boolean;
let deviceCount: number;
let saved: NotificationSettings[];

function show(overrides: Parameters<typeof mockTransport>[0] = {}) {
  return renderWithTransport(<InboxNotifications />, {
    transport: mockTransport({
      "NotificationService.GetNotificationSettings": () =>
        create(GetNotificationSettingsResponseSchema, { sending, channels: push ? [slack, push] : [slack] }),
      "NotificationService.UpdateNotificationSettings": (req: unknown) => {
        const next = (req as { settings: NotificationSettings }).settings;
        saved.push(next);
        const state = { ...(next.channel === NotificationChannel.SLACK ? slack : push!), settings: next };
        if (next.channel === NotificationChannel.SLACK) slack = state;
        else push = state;
        return create(UpdateNotificationSettingsResponseSchema, { channel: state });
      },
      "PushService.ListPushDevices": () =>
        create(ListPushDevicesResponseSchema, {
          available: true,
          devices: Array.from({ length: deviceCount }, (_, i) =>
            create(PushDeviceSchema, { id: `d-${i}`, label: "Phone", createdAt: timestampFromDate(new Date()) }),
          ),
        }),
      ...overrides,
    }),
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  slack = { settings: settings(NotificationChannel.SLACK), connections: [mine] };
  push = undefined;
  sending = true;
  deviceCount = 0;
  saved = [];
});
afterEach(() => setTransport(null));

const slackBox = async () => within(await screen.findByTestId("notification-channel-slack"));
const pushBox = async () => within(await screen.findByTestId("notification-channel-push"));

describe("Slack", () => {
  it("is off until it is turned on, and titles stay out until they are allowed", async () => {
    show();
    const box = await slackBox();
    const toggle = box.getByRole("switch", { name: "Slack messages" });
    expect(toggle).toHaveAttribute("aria-checked", "false");
    expect(box.queryByRole("button", { name: "Send a test to Slack" })).toBeNull();

    await userEvent.click(toggle);
    await waitFor(() => expect(saved).toHaveLength(1));
    expect(saved[0]).toMatchObject({ enabled: true, connectionId: "conn-1", includeChatTitles: false });
    expect(saved[0]!.timeZone).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC");
    expect(box.getByRole("switch", { name: "Include chat titles" })).toHaveAttribute("aria-checked", "false");
    expect(box.getByText(/A title can hold the start of your own first message/)).toBeInTheDocument();
  });

  it("without a connection points to Connectors and cannot be turned on", async () => {
    slack = { settings: settings(NotificationChannel.SLACK), connections: [] };
    show();
    const box = await slackBox();
    expect(box.getByRole("switch", { name: "Slack messages" })).toBeDisabled();
    expect(box.getByRole("link", { name: "Connect it in Connectors" }).getAttribute("href")).toMatch(/connectors$/);
  });

  it("names the connections, and never turns on with one that must be signed in to", async () => {
    slack = {
      settings: settings(NotificationChannel.SLACK),
      connections: [{ ...mine, needsReconnect: true }, { id: "conn-2", name: "Team", orgId: "org-1" }],
    };
    show();
    const box = await slackBox();
    await userEvent.click(box.getByRole("switch", { name: "Slack messages" }));
    await waitFor(() => expect(saved).toHaveLength(1));
    expect(saved[0]!.connectionId).toBe("conn-2");
    expect(box.getByRole("option", { name: "Work (Acme), sign in again" })).toBeDisabled();
    expect(box.getByRole("option", { name: "Team, organization" })).toBeEnabled();
    expect(box.getByText(/only tells you about that organization/)).toBeInTheDocument();
  });

  it("says why it cannot send, and where to put it right", async () => {
    slack = {
      settings: settings(NotificationChannel.SLACK, { enabled: true, connectionId: "conn-1", timeZone: "UTC" }),
      connections: [{ ...mine, needsReconnect: true }],
      problem: NotificationProblem.NEEDS_RECONNECT,
    };
    show();
    const box = await slackBox();
    expect(box.getByRole("status")).toHaveTextContent("must be signed in to again");
    expect(box.getByRole("link", { name: "Open Connectors" })).toBeInTheDocument();
  });

  it("two quick changes are both saved", async () => {
    slack = { settings: settings(NotificationChannel.SLACK, { enabled: true, connectionId: "conn-1", timeZone: "UTC" }), connections: [mine] };
    show();
    const box = await slackBox();
    fireEvent.click(box.getByRole("switch", { name: "Include chat titles" }));
    fireEvent.change(box.getByLabelText("Automation problems"), { target: { value: String(NotificationDelivery.OFF) } });
    await waitFor(() => expect(saved).toHaveLength(2));
    expect(saved[1]).toMatchObject({ includeChatTitles: true, automations: NotificationDelivery.OFF });
    await waitFor(() => expect(box.getByRole("switch", { name: "Include chat titles" })).toHaveAttribute("aria-checked", "true"));
    expect(box.getByLabelText("Automation problems")).toHaveValue(String(NotificationDelivery.OFF));
  });

  it("a failed change goes back to what is stored", async () => {
    show({ "NotificationService.UpdateNotificationSettings": { error: new ConnectError("no", Code.FailedPrecondition) } });
    const box = await slackBox();
    await userEvent.click(box.getByRole("switch", { name: "Slack messages" }));
    await waitFor(() => expect(m.error).toHaveBeenCalled());
    await waitFor(() => expect(box.getByRole("switch", { name: "Slack messages" })).toHaveAttribute("aria-checked", "false"));
  });

  it("saves a time when the field is left", async () => {
    slack = { settings: settings(NotificationChannel.SLACK, { enabled: true, connectionId: "conn-1", timeZone: "UTC" }), connections: [mine] };
    show();
    const box = await slackBox();
    const field = box.getByLabelText("Daily summary at");
    expect(field).toHaveValue("09:00");
    fireEvent.change(field, { target: { value: "07:30" } });
    expect(saved).toHaveLength(0);
    fireEvent.blur(field);
    await waitFor(() => expect(saved).toHaveLength(1));
    expect(saved[0]!.digestMinute).toBe(450);
  });

  it.each([
    [NotificationOutcome.SENT, NotificationProblem.UNSPECIFIED, "success", /Test sent/],
    [NotificationOutcome.UNCERTAIN, NotificationProblem.UNSPECIFIED, "error", /may or may not have arrived/],
    [NotificationOutcome.NOT_SENT, NotificationProblem.NO_ADDRESS, "error", /could not find you/],
  ] as const)("says what became of a test (%s)", async (outcome, problem, kind, text) => {
    slack = { settings: settings(NotificationChannel.SLACK, { enabled: true, connectionId: "conn-1", timeZone: "UTC" }), connections: [mine] };
    show({ "NotificationService.SendTestNotification": { response: create(SendTestNotificationResponseSchema, { outcome, problem }) } });
    await userEvent.click((await slackBox()).getByRole("button", { name: "Send a test to Slack" }));
    await waitFor(() => expect(m[kind]).toHaveBeenCalledWith(expect.stringMatching(text)));
  });
});

describe("push", () => {
  it("has no switch on a server that cannot send it", async () => {
    show();
    await slackBox();
    expect(screen.queryByTestId("notification-channel-push")).toBeNull();
  });

  it("needs a device first", async () => {
    push = { settings: settings(NotificationChannel.PUSH) };
    show();
    const box = await pushBox();
    expect(await box.findByText("Turn push notifications on for a device first.")).toBeInTheDocument();
    expect(box.getByRole("switch", { name: "Send Inbox notifications to these devices" })).toBeDisabled();
  });

  it("a device alone does not turn it on, and it says so", async () => {
    push = { settings: settings(NotificationChannel.PUSH) };
    deviceCount = 1;
    show();
    const box = await pushBox();
    const toggle = box.getByRole("switch", { name: "Send Inbox notifications to these devices" });
    await waitFor(() => expect(toggle).toBeEnabled());
    expect(toggle).toHaveAttribute("aria-checked", "false");
    expect(box.getByText("Adding a device does not turn this on.")).toBeInTheDocument();
    expect(saved).toHaveLength(0);

    await userEvent.click(toggle);
    await waitFor(() => expect(saved).toHaveLength(1));
    expect(saved[0]).toMatchObject({ channel: NotificationChannel.PUSH, enabled: true });
    // A push notification never names a chat, so there is nothing to allow.
    expect(box.queryByRole("switch", { name: "Include chat titles" })).toBeNull();
  });
});

it("says when the server is not sending, and offers no test", async () => {
  sending = false;
  slack = { settings: settings(NotificationChannel.SLACK, { enabled: true, connectionId: "conn-1", timeZone: "UTC" }), connections: [mine] };
  show();
  const box = await slackBox();
  expect(screen.getByText(/not sending notifications right now/)).toBeInTheDocument();
  expect(box.getByRole("button", { name: "Send a test to Slack" })).toBeDisabled();
});

it("a failed read offers another try", async () => {
  show({ "NotificationService.GetNotificationSettings": { error: new ConnectError("down", Code.Internal) } });
  expect(await screen.findByText("Could not load your notification settings.", {}, { timeout: 5000 })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
});

it("reads and writes times of day", () => {
  expect(timeOf(0)).toBe("00:00");
  expect(timeOf(1439)).toBe("23:59");
  expect(minuteOf("07:05")).toBe(425);
  expect(minuteOf("24:00")).toBeNull();
  expect(minuteOf("")).toBeNull();
});
