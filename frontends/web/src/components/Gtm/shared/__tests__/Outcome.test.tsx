// Copyright (c) 2026 Reliant Labs

/**
 * A sent email's Outcome in its dialog: the thread oldest first, ours apart
 * from the replies, every message's text as inert text (an HTML or script
 * payload stays characters), auto-replies labelled and collapsed, truncated
 * bodies marked; "Check for replies" only for the sender (anyone else sees
 * it disabled, and why), its refresh_note shown; "No response needed" while
 * the thread needs one; and the empty and error states.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmEmailDirection, GtmEmailMessageSchema, GtmItemThreadStateSchema, type GetItemThreadRequest, type GtmEmailMessage } from "@/gen/reliant/v1/gtm_outcomes_pb";
import { GtmChannelMode, GtmChannelSchema, GtmItemFormat, GtmItemSchema, GtmItemStatus, type GtmItem } from "@/gen/reliant/v1/gtm_pb";

import { ItemDialog } from "../ItemDialog";
import { SENDER_ONLY_HINT, threadOrder } from "../Outcome";
import { renderGtm, TEST_ORG } from "./gtmHarness";

vi.mock("@/lib/toast-manager", () => ({ toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn() } }));
vi.mock("../../Approvals/usePersonNames", () => ({ usePersonNames: () => (id: string) => ({ "user-ada": "Ada Lovelace" })[id] ?? id }));

afterEach(() => cleanup());

const at = (iso: string) => timestampFromDate(new Date(iso));

const sent = create(GtmItemSchema, {
  id: "item-sent",
  orgId: TEST_ORG,
  format: GtmItemFormat.COLD_OUTREACH,
  channelId: "ch-email",
  title: "Intro to the office",
  bodyMd: "Hi Morgan, would a short call help?",
  status: GtmItemStatus.SENT,
  emailTo: ["morgan@example.com"],
  emailSubject: "Fresh beans",
  sentAt: at("2026-11-20T10:00:00Z"),
  sentBy: "user-sam",
  needsResponse: true,
  lastInboundAt: at("2026-11-22T09:00:00Z"),
  revision: 2,
});

const msg = (id: string, direction: GtmEmailDirection, iso: string, bodyText: string, extra: Pick<Partial<GtmEmailMessage>, "bodyTruncated" | "autoReply" | "fromAddr"> = {}) =>
  create(GtmEmailMessageSchema, { id, itemId: sent.id, direction, fromAddr: direction === GtmEmailDirection.OUTBOUND ? "Sam <sam@example.com>" : "Morgan <morgan@example.com>", sentAt: at(iso), bodyText, ...extra });

const PAYLOAD = `<b>bold?</b> <script>window.__pwned = true</script> <img src=x onerror="window.__pwned = true">`;

const thread = [
  msg("m1", GtmEmailDirection.OUTBOUND, "2026-11-20T10:00:00Z", "Hi Morgan, would a short call help?"),
  msg("m3", GtmEmailDirection.INBOUND, "2026-11-22T09:00:00Z", `Yes please.\n${PAYLOAD}`, { bodyTruncated: true }),
  msg("m2", GtmEmailDirection.INBOUND, "2026-11-20T10:05:00Z", "I am out of the office until Monday.", { autoReply: true, fromAddr: "Jordan <jordan@example.com>" }),
];

const state = (item: GtmItem, extra: Record<string, unknown> = {}) =>
  create(GtmItemThreadStateSchema, { itemId: item.id, needsResponse: item.needsResponse, lastInboundAt: item.lastInboundAt, sentBy: item.sentBy, ...extra });

const gmail = create(GtmChannelSchema, { id: "ch-email", orgId: TEST_ORG, key: "email", name: "Email", mode: GtmChannelMode.INTEGRATED, integrationKind: "gmail" });

const reads = (item: GtmItem = sent) => ({
  "GtmService.GetItem": () => ({ item }),
  "GtmService.ListCampaigns": { response: { campaigns: [] } },
  "GtmService.ListChannels": { response: { channels: [gmail] } },
  "GtmService.ListAssets": { response: { assets: [] } },
  "GtmService.CheckClaims": { response: { findings: [] } },
});

const threadHandler = (canRefresh: boolean, messages = thread, item: GtmItem = sent) =>
  vi.fn((req: unknown) => {
    const r = req as GetItemThreadRequest;
    return { state: state(item), messages, canRefresh, refreshed: false, refreshNote: r.refresh ? (canRefresh ? "Gmail had nothing new." : "Only the sender can refresh.") : "" };
  });

describe("threadOrder", () => {
  it("puts the thread oldest first, keeping the server's order for a tie", () => {
    expect(threadOrder(thread).map((m) => m.id)).toEqual(["m1", "m2", "m3"]);
    const tie = [msg("a", GtmEmailDirection.INBOUND, "2026-11-20T10:00:00Z", "a"), msg("b", GtmEmailDirection.INBOUND, "2026-11-20T10:00:00Z", "b")];
    expect(threadOrder(tie).map((m) => m.id)).toEqual(["a", "b"]);
  });
});

describe("ItemDialog's Outcome", () => {
  it("shows the thread oldest first, ours apart from the replies, and an HTML or script payload as inert text", async () => {
    renderGtm(<ItemDialog item={sent} onClose={() => {}} />, { ...reads(), "GtmService.GetItemThread": threadHandler(true) });
    const list = await screen.findByRole("list", { name: "Email thread, oldest first" });
    const rows = within(list).getAllByRole("article");
    expect(rows.map((r) => r.getAttribute("aria-label"))).toEqual(["Sent from Sam <sam@example.com>", "Auto-reply from Jordan <jordan@example.com>", "Reply from Morgan <morgan@example.com>"]);
    expect(rows[0]).toHaveAttribute("data-direction", "outbound");
    expect(within(rows[0]!).getByText("Sent")).toBeInTheDocument();
    expect(rows[2]).toHaveAttribute("data-direction", "inbound");
    expect(within(rows[2]!).getByText("From outside")).toBeInTheDocument();

    // The payload is characters on the screen, never elements.
    const body = within(rows[2]!).getByTestId("gtm-outcome-body");
    expect(body.textContent).toContain(PAYLOAD);
    expect(body.querySelector("b, script, img")).toBeNull();
    expect(screen.getByTestId("gtm-item-outcome").querySelector("script, img")).toBeNull();
    expect((window as { __pwned?: boolean }).__pwned).toBeUndefined();
  });

  it("isolates a sender, subject and body that carry bidi controls (U+202E), so they cannot reorder the text around them", async () => {
    const RLO = "\u202E";
    const spoof = msg("mx", GtmEmailDirection.INBOUND, "2026-11-22T09:00:00Z", `Invoice ${RLO}fdp.exe`, { fromAddr: `Eve ${RLO}moc.elpmaxe@eve` });
    const withSubject = create(GtmEmailMessageSchema, { ...spoof, subject: `Re: ${RLO}gnp.exe` });
    renderGtm(<ItemDialog item={sent} onClose={() => {}} />, { ...reads(), "GtmService.GetItemThread": threadHandler(true, [withSubject]) });
    const reply = await screen.findByRole("article", { name: `Reply from Eve ${RLO}moc.elpmaxe@eve` });
    const from = within(reply).getByTestId("gtm-outcome-from");
    expect(from.tagName).toBe("BDI");
    expect(from.textContent).toBe(`Eve ${RLO}moc.elpmaxe@eve`);
    const subject = within(reply).getByTestId("gtm-outcome-subject");
    expect(subject.tagName).toBe("BDI");
    expect(subject.textContent).toBe(`Re: ${RLO}gnp.exe`);
    const body = within(reply).getByTestId("gtm-outcome-body");
    expect(body).toHaveAttribute("dir", "auto");
    expect(body.textContent).toBe(`Invoice ${RLO}fdp.exe`);
  });

  it("marks a truncated body", async () => {
    renderGtm(<ItemDialog item={sent} onClose={() => {}} />, { ...reads(), "GtmService.GetItemThread": threadHandler(true) });
    const reply = await screen.findByRole("article", { name: "Reply from Morgan <morgan@example.com>" });
    expect(within(reply).getByText("Truncated")).toBeInTheDocument();
    expect(within(reply).getByTestId("gtm-outcome-truncated")).toHaveTextContent("only the start of this message is stored");
  });

  it("labels an auto-reply and keeps it collapsed until asked", async () => {
    renderGtm(<ItemDialog item={sent} onClose={() => {}} />, { ...reads(), "GtmService.GetItemThread": threadHandler(true) });
    const auto = await screen.findByRole("article", { name: "Auto-reply from Jordan <jordan@example.com>" });
    expect(within(auto).getByText("Auto-reply")).toBeInTheDocument();
    expect(screen.queryByText("I am out of the office until Monday.")).not.toBeInTheDocument();
    const toggle = within(auto).getByRole("button", { name: /Show the auto-reply/ });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(within(auto).getByText("I am out of the office until Monday.")).toBeInTheDocument();
  });

  it("disables Check for replies for anyone but the sender, and says why", async () => {
    const getThread = threadHandler(false);
    renderGtm(<ItemDialog item={sent} onClose={() => {}} />, { ...reads(), "GtmService.GetItemThread": getThread });
    await screen.findByRole("list", { name: "Email thread, oldest first" });
    const button = screen.getByRole("button", { name: "Check for replies" });
    expect(button).toBeDisabled();
    expect(button).toHaveAccessibleDescription(SENDER_ONLY_HINT);
    fireEvent.click(button);
    expect(getThread.mock.calls.every(([req]) => !(req as GetItemThreadRequest).refresh)).toBe(true);
  });

  it("lets the sender check for replies: it reads with refresh, shows the new thread and the refresh note", async () => {
    let messages = thread.slice(0, 1);
    const getThread = vi.fn((req: unknown) => {
      const r = req as GetItemThreadRequest;
      if (r.refresh) messages = thread;
      return { state: state(sent), messages, canRefresh: true, refreshed: r.refresh, refreshNote: r.refresh ? "Found 2 new messages." : "" };
    });
    renderGtm(<ItemDialog item={sent} onClose={() => {}} />, { ...reads(), "GtmService.GetItemThread": getThread });
    await screen.findByRole("article", { name: "Sent from Sam <sam@example.com>" });
    expect(screen.queryByRole("article", { name: "Reply from Morgan <morgan@example.com>" })).not.toBeInTheDocument();
    const button = screen.getByRole("button", { name: "Check for replies" });
    expect(button).toBeEnabled();
    expect(screen.queryByTestId("gtm-outcome-sender-only")).not.toBeInTheDocument();
    fireEvent.click(button);
    await waitFor(() => expect(getThread).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, itemId: sent.id, refresh: true })));
    expect(await screen.findByTestId("gtm-outcome-refresh-note")).toHaveTextContent("Found 2 new messages.");
    expect(await screen.findByRole("article", { name: "Reply from Morgan <morgan@example.com>" })).toBeInTheDocument();
  });

  it("marks the thread no response needed, as DismissItemResponse, and shows who did", async () => {
    let item = sent;
    const dismiss = vi.fn(() => {
      item = create(GtmItemSchema, { ...sent, needsResponse: false, responseDismissedAt: at("2026-11-23T08:00:00Z"), responseDismissedBy: "user-ada" });
      return { state: state(item, { responseDismissedAt: item.responseDismissedAt, responseDismissedBy: item.responseDismissedBy }) };
    });
    const getThread = vi.fn(() => ({ state: state(item, { responseDismissedAt: item.responseDismissedAt, responseDismissedBy: item.responseDismissedBy }), messages: thread, canRefresh: true }));
    renderGtm(<ItemDialog item={sent} onClose={() => {}} />, { ...reads(), "GtmService.GetItem": () => ({ item }), "GtmService.GetItemThread": getThread, "GtmService.DismissItemResponse": dismiss });
    const outcome = await screen.findByTestId("gtm-item-outcome");
    expect(within(outcome).getByText("Needs response")).toBeInTheDocument();
    fireEvent.click(within(outcome).getByRole("button", { name: "No response needed" }));
    await waitFor(() => expect(dismiss).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, itemId: sent.id })));
    expect(await screen.findByTestId("gtm-outcome-dismissed")).toHaveTextContent("Marked no response needed by Ada Lovelace");
    expect(within(outcome).queryByText("Needs response")).not.toBeInTheDocument();
    expect(within(outcome).queryByRole("button", { name: "No response needed" })).not.toBeInTheDocument();
  });

  it("offers no dismissal when the thread needs no response", async () => {
    const quiet = create(GtmItemSchema, { ...sent, needsResponse: false });
    renderGtm(<ItemDialog item={quiet} onClose={() => {}} />, { ...reads(quiet), "GtmService.GetItemThread": threadHandler(true, thread, quiet) });
    await screen.findByRole("list", { name: "Email thread, oldest first" });
    expect(screen.queryByRole("button", { name: "No response needed" })).not.toBeInTheDocument();
  });

  it("says when nothing is stored for the thread yet", async () => {
    renderGtm(<ItemDialog item={sent} onClose={() => {}} />, { ...reads(), "GtmService.GetItemThread": threadHandler(true, []) });
    expect(await screen.findByTestId("gtm-outcome-empty")).toHaveTextContent("Nothing stored for this thread yet.");
  });

  it("says when the thread could not be read, with Try again", async () => {
    renderGtm(<ItemDialog item={sent} onClose={() => {}} />, { ...reads(), "GtmService.GetItemThread": { error: new ConnectError("boom", Code.Internal) } });
    const error = await screen.findByTestId("gtm-outcome-error");
    expect(error).toHaveTextContent("Couldn't load this email's thread.");
    expect(within(error).getByRole("button", { name: "Try again" })).toBeInTheDocument();
    // With no answer there is nothing to decide who may refresh on: no button, rather than a disabled one with no reason.
    expect(screen.queryByRole("button", { name: "Check for replies" })).not.toBeInTheDocument();
  });

  it("is not shown for an email that has not been sent", async () => {
    const draft = create(GtmItemSchema, { ...sent, status: GtmItemStatus.APPROVED, sentAt: undefined, sentBy: "", needsResponse: false });
    const getThread = threadHandler(true);
    renderGtm(<ItemDialog item={draft} onClose={() => {}} />, { ...reads(draft), "GtmService.GetItemThread": getThread });
    await screen.findByTestId("gtm-item-dialog");
    expect(screen.queryByTestId("gtm-item-outcome")).not.toBeInTheDocument();
    expect(getThread).not.toHaveBeenCalled();
  });
});
