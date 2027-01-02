// Copyright (c) 2026 Reliant Labs

/**
 * The item drawer: Approve is a person's write on the revision on screen, a
 * conflict refreshes rather than overwrites, findings are CheckClaims' live
 * answer on the body, and an email has no send button, only its fields
 * read-only and how sending happens. The lifecycle's other moves (schedule,
 * pause, resume) show only where they are allowed; an edit of an approved
 * item says it goes back to review; a sent item is read-only; a refusal says
 * why. On a manual channel a person records the URL and marks it published;
 * a post on a channel with a compose network opens on that network's compose
 * page and records the post's link (RecordItemPublication);
 * a held email is resolved by a person; files upload in three steps and say
 * when storage is unavailable.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  GtmAssetSchema,
  GtmAssetSource,
  GtmAssetStatus,
  GtmChannelMode,
  GtmChannelSchema,
  GtmChannelStatus,
  GtmItemCallerSchema,
  GtmItemFormat,
  GtmItemSchema,
  GtmItemStatus,
  GtmPublicationSchema,
  GtmPublicationSource,
  GtmPublicationStatus,
  GtmSendMethod,
  GtmUnfinishedMarkerKind,
  GtmUnfinishedMarkerSchema,
  type MarkItemEmailSentRequest,
  type RecordItemPublicationRequest,
  type UpdateItemRequest,
} from "@/gen/reliant/v1/gtm_pb";
import { useGetItem } from "@/hooks/gtm-service-hooks_gen";

import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import { ItemDialog, newestItem } from "../ItemDialog";
import { SENT_BACK } from "../SendBack";
import { REVISION_CONFLICT_MESSAGE } from "../writes";
import { renderGtm, TEST_ORG } from "./gtmHarness";

const toasts = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const post = create(GtmItemSchema, {
  id: "item-1",
  orgId: TEST_ORG,
  format: GtmItemFormat.LONG_POST,
  channelId: "ch-blog",
  title: "Launch post",
  bodyMd: "Reliant runs on your own machine.",
  status: GtmItemStatus.REVIEW,
  revision: 3,
});

const email = create(GtmItemSchema, {
  ...post,
  id: "item-2",
  format: GtmItemFormat.EMAIL,
  channelId: "ch-email",
  title: "Beta invite",
  emailTo: ["ada@example.com"],
  emailSubject: "You're in",
});

const blog = create(GtmChannelSchema, { id: "ch-blog", orgId: TEST_ORG, key: "blog", name: "Blog", mode: GtmChannelMode.MANUAL, manualInstructionsMd: "Publish via the site repo, then record the URL." });
const gmail = create(GtmChannelSchema, { id: "ch-email", orgId: TEST_ORG, key: "email", name: "Email", mode: GtmChannelMode.INTEGRATED, integrationKind: "gmail" });

const reads = {
  "GtmService.ListCampaigns": { response: { campaigns: [] } },
  "GtmService.ListChannels": { response: { channels: [blog, gmail] } },
  "GtmService.ListAssets": { response: { assets: [] } },
  "GtmService.ListShareLinks": { response: { links: [] } },
  "GtmService.CheckClaims": { response: { findings: [] } },
};

describe("ItemDialog", () => {
  it.each([false, true])("never exposes seeded email mailto before a successful caller read (failed %s)", async (failed) => {
    const item = create(GtmItemSchema, { ...email, status: GtmItemStatus.APPROVED, reviewerUserId: "u-alice", reviewerEnforced: true });
    let answer!: (value: unknown) => void;
    const pending = new Promise((resolve) => { answer = resolve; });
    renderGtm(<ItemDialog item={item} onClose={() => {}} />, {
      ...reads,
      "GtmService.GetItem": failed ? { error: new ConnectError("boom", Code.Unavailable) } : () => pending,
    });
    expect(await screen.findByText("Beta invite")).toBeInTheDocument();
    expect(document.querySelector('a[href^="mailto:"]')).toBeNull();
    if (failed) {
      await screen.findByText(/Couldn't read the latest version of this item/);
    } else {
      answer({ item, caller: { userId: "u-bob" } });
      await screen.findByText(/Only its reviewer approves and sends it/);
    }
    expect(document.querySelector('a[href^="mailto:"]')).toBeNull();
  });
  it("approves on the revision on screen, as a person", async () => {
    const update = vi.fn(() => ({ item: { ...post, status: GtmItemStatus.APPROVED, revision: 4 } }));
    renderGtm(<ItemDialog item={post} onClose={() => {}} />, { ...reads, "GtmService.UpdateItem": update });
    fireEvent.click(await screen.findByRole("button", { name: "Approve: Launch post" }));
    const dialog = await screen.findByTestId("person-action-dialog-approve");
    expect(within(dialog).getByText("Only a person")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "item-1", expectedRevision: 3, status: GtmItemStatus.APPROVED }));
  });

  it("says a conflict happened and reads again, rather than overwriting", async () => {
    const { queryClient } = renderGtm(<ItemDialog item={post} onClose={() => {}} />, {
      ...reads,
      "GtmService.UpdateItem": { error: new ConnectError("revision moved", Code.Aborted) },
    });
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    fireEvent.click(await screen.findByRole("button", { name: "Approve: Launch post" }));
    fireEvent.click(await screen.findByRole("button", { name: "Approve" }));
    await waitFor(() => expect(toasts.warning).toHaveBeenCalledWith(REVISION_CONFLICT_MESSAGE));
    expect(invalidate).toHaveBeenCalled();
    expect(toasts.error).not.toHaveBeenCalled();
  });

  it("starts an edit again from the current version after a conflict, so a second Save cannot overwrite it", async () => {
    // The page holds the item it read: GetItem answers whatever the server has now.
    let server = post;
    const theirs = create(GtmItemSchema, { ...post, title: "Their title", revision: 4 });
    const update = vi.fn((req: unknown) => {
      if ((req as { expectedRevision: number }).expectedRevision === 3) {
        server = theirs;
        throw new ConnectError("revision moved", Code.Aborted);
      }
      return { item: theirs };
    });
    function Host() {
      const q = useGetItem({ orgId: TEST_ORG, id: "item-1" }, { enabled: true });
      return <ItemDialog item={q.data?.item ?? null} onClose={() => {}} />;
    }
    renderGtm(<Host />, { ...reads, "GtmService.GetItem": () => ({ item: server }), "GtmService.UpdateItem": update });
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Title"), { target: { value: "My title" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(toasts.warning).toHaveBeenCalledWith(REVISION_CONFLICT_MESSAGE));
    // The re-read moved the item to revision 4: the editor shows it, not the stale edit.
    await waitFor(() => expect(screen.getByLabelText("Title")).toHaveValue("Their title"));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(update).toHaveBeenCalledTimes(2));
    expect(update).toHaveBeenLastCalledWith(expect.objectContaining({ expectedRevision: 4 }));
    expect(update).toHaveBeenLastCalledWith(expect.not.objectContaining({ title: expect.anything() }));
  });

  it("offers no archived channel to move to, but keeps the one the item is on", async () => {
    const old = create(GtmChannelSchema, { id: "ch-old", orgId: TEST_ORG, key: "old", name: "Old forum", mode: GtmChannelMode.MANUAL, status: GtmChannelStatus.ARCHIVED });
    const gone = create(GtmChannelSchema, { id: "ch-gone", orgId: TEST_ORG, key: "gone", name: "Gone forum", mode: GtmChannelMode.MANUAL, status: GtmChannelStatus.ARCHIVED });
    const onOld = create(GtmItemSchema, { ...post, channelId: "ch-old" });
    renderGtm(<ItemDialog item={onOld} onClose={() => {}} />, { ...reads, "GtmService.ListChannels": { response: { channels: [blog, gmail, old, gone] } } });
    await screen.findByText("Old forum");
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    const picker = screen.getByLabelText("Channel");
    const names = within(picker).getAllByRole("option").map((o) => o.textContent);
    expect(names).toEqual(["No channel yet", "Blog", "Email", "Old forum"]);
  });

  it("opens where an item went out in a new tab, without an opener", async () => {
    const out = create(GtmItemSchema, { ...post, status: GtmItemStatus.PUBLISHED, publishedUrl: "https://blog.example/launch" });
    renderGtm(<ItemDialog item={out} onClose={() => {}} />, reads);
    const link = await screen.findByRole("link", { name: /blog\.example\/launch/ });
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    cleanup();

    // Anything but http(s) is shown as text, never as a link.
    renderGtm(<ItemDialog item={create(GtmItemSchema, { ...out, publishedUrl: "javascript:alert(1)" })} onClose={() => {}} />, reads);
    expect(await screen.findByText("javascript:alert(1)")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /alert/ })).not.toBeInTheDocument();
  });

  it("checks the body's claims live, and counts what blocks", async () => {
    const check = vi.fn(() => ({
      findings: [
        { mention: "your own machine", blocking: false, claimText: "Runs on the user's machine" },
        { mention: "SOC 2", blocking: true, reason: "unverified" },
        { mention: "free", blocking: true, reason: "ambiguous negation" },
        { mention: "$7", kind: 1, blocking: false, claimText: "Render's Starter plan costs $7 a month", claimVerifiedByKind: 2 },
      ],
      blocking: true,
    }));
    renderGtm(<ItemDialog item={post} onClose={() => {}} />, { ...reads, "GtmService.CheckClaims": check });
    expect(await screen.findByText("· 2 blocking")).toBeInTheDocument();
    expect(screen.getByText("SOC 2")).toBeInTheDocument();
    // The reason shows as written, so it is plain words.
    expect(screen.getByText(": ambiguous negation")).toBeInTheDocument();
    // A fact an agent verified says so: the server found its quote at the source.
    expect(screen.getByText(": supported by “Render's Starter plan costs $7 a month”, verified by an agent on a quote the server found at its source")).toBeInTheDocument();
    expect(check).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, text: post.bodyMd }));
  });

  it("shows an email's recipients and subject read-only, with no send button", async () => {
    renderGtm(<ItemDialog item={email} onClose={() => {}} />, reads);
    expect(await screen.findByText("ada@example.com")).toBeInTheDocument();
    expect(screen.getByText("You're in")).toBeInTheDocument();
    expect(screen.getByTestId("gtm-email-send-note")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /send(?! back to draft)/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("opens an approved email in the mail app and marks it sent from there, on the revision opened", async () => {
    const approved = create(GtmItemSchema, { ...email, status: GtmItemStatus.APPROVED, bodyMd: "Hi Ada,\nWelcome." });
    const mark = vi.fn((req: MarkItemEmailSentRequest) => ({
      item: { ...approved, status: GtmItemStatus.SENT, sentVia: GtmSendMethod.MAIL_APP, revision: req.expectedRevision + 1 },
    }));
    renderGtm(<ItemDialog item={approved} onClose={() => {}} />, { ...reads, "GtmService.GetItem": { response: { item: approved, caller: { userId: "u-alice" } } }, "GtmService.MarkItemEmailSent": (req: unknown) => mark(req as MarkItemEmailSentRequest) });
    const step = await screen.findByTestId("gtm-mail-app-step");
    expect(within(step).getByRole("link", { name: /Open in mail app/ })).toHaveAttribute(
      "href",
      "mailto:ada@example.com?subject=You're%20in&body=Hi%20Ada%2C%0D%0AWelcome.",
    );
    expect(within(step).queryByTestId("gtm-mail-app-no-body")).not.toBeInTheDocument();
    fireEvent.click(within(step).getByRole("button", { name: "Mark as sent" }));
    expect(mark).not.toHaveBeenCalled();
    fireEvent.click(within(step).getByRole("button", { name: "I sent it" }));
    await waitFor(() => expect(mark).toHaveBeenCalled());
    expect(mark).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "item-2", expectedRevision: 3 }));
    expect(await screen.findByText(/Sent from your mail app/)).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-mail-app-step")).not.toBeInTheDocument();
  });

  it.each([GtmItemStatus.REVIEW, GtmItemStatus.APPROVED])("offers someone who is not an email's reviewer only to take it over (status %s)", async (status) => {
    const item = create(GtmItemSchema, { ...email, status, reviewerUserId: "u-alice", reviewerEnforced: true });
    const caller = create(GtmItemCallerSchema, { userId: "u-bob", sendsFrom: "bob@example.com" });
    const view = (reviewerUserId: string) => ({ ...reads, "GtmService.GetItem": { response: { item: { ...item, reviewerUserId }, caller } } });
    renderGtm(<ItemDialog item={item} onClose={() => {}} />, view("u-alice"));
    expect(await screen.findByTestId("gtm-assign-to-me")).toHaveTextContent("bob@example.com");
    expect(screen.queryByRole("button", { name: /^Approve/ })).toBeNull();
    expect(screen.queryByRole("link", { name: /Open in mail app/ })).toBeNull();
    cleanup();

    renderGtm(<ItemDialog item={create(GtmItemSchema, { ...item, reviewerUserId: "u-bob" })} onClose={() => {}} />, view("u-bob"));
    expect(await screen.findByText("Sends from")).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-assign-to-me")).toBeNull();
    if (status === GtmItemStatus.REVIEW) expect(screen.getByRole("button", { name: /^Approve/ })).toBeInTheDocument();
    else expect(screen.getByRole("link", { name: /Open in mail app/ })).toBeInTheDocument();
  });

  it.each(["mail app", "copy", "manual"])("requires restarting the %s send flow when the live revision changes", async (flow) => {
    const approved = create(GtmItemSchema, { ...email, status: GtmItemStatus.APPROVED });
    let server = approved;
    const mark = vi.fn(() => ({ item: { ...server, status: GtmItemStatus.SENT, revision: server.revision + 1 } }));
    const { queryClient } = renderGtm(<ItemDialog item={approved} onClose={() => {}} />, {
      ...reads,
      "GtmService.GetItem": () => ({ item: server, caller: { userId: "u-alice" } }),
      "GtmService.MarkItemEmailSent": mark,
    });
    const step = await screen.findByTestId("gtm-mail-app-step");
    if (flow === "mail app") {
      const link = within(step).getByRole("link", { name: /Open in mail app/ });
      // Exercise the click without asking jsdom to navigate to a mail client.
      link.addEventListener("click", (event) => event.preventDefault());
      fireEvent.click(link);
    } else if (flow === "copy") {
      fireEvent.click(within(step).getByRole("button", { name: "Copy body" }));
    } else {
      fireEvent.click(within(step).getByRole("button", { name: "Mark as sent" }));
    }
    server = create(GtmItemSchema, { ...approved, bodyMd: "Edited and reapproved elsewhere", revision: approved.revision + 2 });
    await queryClient.invalidateQueries();
    await screen.findByText(/This email changed/);
    if (flow !== "manual") {
      // Even starting confirmation after the refresh must not adopt the newer revision.
      expect(within(step).getByRole("button", { name: "Mark as sent" })).toBeDisabled();
      fireEvent.click(within(step).getByRole("button", { name: "Mark as sent" }));
      expect(within(step).queryByRole("button", { name: "I sent it" })).not.toBeInTheDocument();
    } else {
      expect(within(step).getByRole("button", { name: "I sent it" })).toBeDisabled();
      fireEvent.click(within(step).getByRole("button", { name: "I sent it" }));
    }
    expect(mark).not.toHaveBeenCalled();
    fireEvent.click(within(step).getByRole("button", { name: /Copy body|Copied/ }));
    if (flow !== "manual") fireEvent.click(within(step).getByRole("button", { name: "Mark as sent" }));
    fireEvent.click(within(step).getByRole("button", { name: "I sent it" }));
    await waitFor(() => expect(mark).toHaveBeenCalledWith(expect.objectContaining({ expectedRevision: server.revision })));
  });

  it.each(["mail app", "copy", "manual"])("retains the %s send revision through review and reapproval", async (flow) => {
    const approved = create(GtmItemSchema, { ...email, status: GtmItemStatus.APPROVED });
    let server = approved;
    const mark = vi.fn(() => ({ item: { ...server, status: GtmItemStatus.SENT, revision: server.revision + 1 } }));
    const { queryClient } = renderGtm(<ItemDialog item={approved} onClose={() => {}} />, {
      ...reads,
      "GtmService.GetItem": () => ({ item: server, caller: { userId: "u-alice" } }),
      "GtmService.MarkItemEmailSent": mark,
    });
    const step = await screen.findByTestId("gtm-mail-app-step");
    if (flow === "mail app") {
      const link = within(step).getByRole("link", { name: /Open in mail app/ });
      link.addEventListener("click", (event) => event.preventDefault());
      fireEvent.click(link);
    } else {
      fireEvent.click(within(step).getByRole("button", { name: flow === "copy" ? "Copy body" : "Mark as sent" }));
    }

    server = create(GtmItemSchema, { ...approved, status: GtmItemStatus.REVIEW, bodyMd: "Edited elsewhere", revision: approved.revision + 1 });
    await queryClient.invalidateQueries();
    await waitFor(() => expect(screen.queryByTestId("gtm-mail-app-step")).not.toBeInTheDocument());
    server = create(GtmItemSchema, { ...server, status: GtmItemStatus.APPROVED, revision: server.revision + 1 });
    await queryClient.invalidateQueries();
    const reopened = await screen.findByTestId("gtm-mail-app-step");
    expect(within(reopened).getByText(/This email changed/)).toBeInTheDocument();
    const confirm = within(reopened).getByRole("button", { name: "Mark as sent" });
    expect(confirm).toBeDisabled();
    fireEvent.click(confirm);
    expect(within(reopened).queryByRole("button", { name: "I sent it" })).not.toBeInTheDocument();
    expect(mark).not.toHaveBeenCalled();

    fireEvent.click(within(reopened).getByRole("button", { name: "Copy body" }));
    fireEvent.click(confirm);
    fireEvent.click(within(reopened).getByRole("button", { name: "I sent it" }));
    await waitFor(() => expect(mark).toHaveBeenCalledWith(expect.objectContaining({ expectedRevision: server.revision })));
  });

  it("opens a long approved email without its body, saying to paste it", async () => {
    const approved = create(GtmItemSchema, { ...email, status: GtmItemStatus.APPROVED, bodyMd: "word ".repeat(800) });
    renderGtm(<ItemDialog item={approved} onClose={() => {}} />, { ...reads, "GtmService.GetItem": { response: { item: approved, caller: { userId: "u-alice" } } } });
    const step = await screen.findByTestId("gtm-mail-app-step");
    expect(within(step).getByTestId("gtm-mail-app-no-body")).toBeInTheDocument();
    expect(within(step).getByRole("link", { name: /Open in mail app/ })).toHaveAttribute("href", "mailto:ada@example.com?subject=You're%20in");
    expect(within(step).getByRole("button", { name: "Copy body" })).toBeInTheDocument();
    expect(within(step).getByTestId("gtm-mail-app-no-body")).toHaveTextContent("opens without its body");
  });

  it("names a subject too long for a mail link, with Copy subject", async () => {
    const approved = create(GtmItemSchema, { ...email, status: GtmItemStatus.APPROVED, emailSubject: "🚀".repeat(500) });
    renderGtm(<ItemDialog item={approved} onClose={() => {}} />, { ...reads, "GtmService.GetItem": { response: { item: approved, caller: { userId: "u-alice" } } } });
    const step = await screen.findByTestId("gtm-mail-app-step");
    expect(within(step).getByTestId("gtm-mail-app-no-body")).toHaveTextContent("opens without its subject and body");
    expect(within(step).getByRole("link", { name: /Open in mail app/ })).toHaveAttribute("href", "mailto:ada@example.com");
    expect(within(step).getByRole("button", { name: "Copy subject" })).toBeInTheDocument();
    expect(within(step).queryByRole("button", { name: "Copy recipients" })).not.toBeInTheDocument();
  });

  it("offers no mail app for an email that is not approved, or has no recipients", async () => {
    renderGtm(<ItemDialog item={create(GtmItemSchema, { ...email, status: GtmItemStatus.APPROVED, emailTo: [] })} onClose={() => {}} />, reads);
    expect(await screen.findByTestId("gtm-item-dialog")).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-mail-app-step")).not.toBeInTheDocument();
  });

  it("edits an approved item, saying it goes back to review", async () => {
    const approved = create(GtmItemSchema, { ...post, status: GtmItemStatus.APPROVED });
    const update = vi.fn(() => ({ item: { ...approved, status: GtmItemStatus.REVIEW, revision: 4 } }));
    renderGtm(<ItemDialog item={approved} onClose={() => {}} />, { ...reads, "GtmService.UpdateItem": update });
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    expect(screen.getByTestId("gtm-item-edit-review-note")).toHaveTextContent("back to review");
    fireEvent.change(screen.getByLabelText("Body"), { target: { value: "New copy." } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: "item-1", expectedRevision: 3, bodyMd: "New copy." }));
    expect(update).toHaveBeenCalledWith(expect.not.objectContaining({ status: expect.anything() }));
  });

  describe("sending an item in review back", () => {
    const open = async (over: object = {}, item = post) => {
      const result = renderGtm(<ItemDialog item={item} onClose={() => {}} />, { ...reads, ...over });
      fireEvent.click(await screen.findByRole("button", { name: `Send back to draft: ${item.title}` }));
      await screen.findByTestId("gtm-send-back");
      return result;
    };
    const why = () => screen.getByLabelText("What should change?");
    const confirm = () => screen.getByRole("button", { name: "Send back" });

    it("returns it to draft with the reason, on the revision on screen", async () => {
      const update = vi.fn((_: unknown) => ({ item: { ...post, status: GtmItemStatus.DRAFT, revision: 4 } }));
      await open({ "GtmService.UpdateItem": update });
      fireEvent.change(why(), { target: { value: "  Too formal.  " } });
      fireEvent.click(confirm());
      await waitFor(() => expect(screen.queryByTestId("gtm-send-back")).not.toBeInTheDocument());
      expect(update).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "item-1", expectedRevision: 3, status: GtmItemStatus.DRAFT, feedbackReason: "Too formal." }));
      expect(toasts.success).toHaveBeenCalledWith(SENT_BACK);
      expect(screen.queryByRole("button", { name: "Send back to draft: Launch post" })).not.toBeInTheDocument();
    });

    it("needs no reason, and then sends none", async () => {
      const update = vi.fn((_: unknown) => ({ item: { ...post, status: GtmItemStatus.DRAFT, revision: 4 } }));
      await open({ "GtmService.UpdateItem": update });
      expect(screen.getByRole("button", { name: "Send back and ask for a rewrite" })).toBeDisabled();
      fireEvent.click(confirm());
      await waitFor(() => expect(update).toHaveBeenCalled());
      expect((update.mock.calls[0]![0] as UpdateItemRequest).feedbackReason).toBeUndefined();
    });

    it("keeps what the person typed when the write is refused", async () => {
      await open({ "GtmService.UpdateItem": { error: new ConnectError("revision moved", Code.Aborted) } });
      fireEvent.change(why(), { target: { value: "Too formal." } });
      fireEvent.click(confirm());
      await waitFor(() => expect(toasts.warning).toHaveBeenCalledWith(REVISION_CONFLICT_MESSAGE));
      expect(why()).toHaveValue("Too formal.");
      expect(toasts.success).not.toHaveBeenCalled();
    });

    it("asks for the rewrite only once the item is back in draft", async () => {
      let refuse = true;
      await open({
        "GtmService.UpdateItem": () => {
          if (refuse) throw new ConnectError("down", Code.Unavailable);
          return { item: { ...post, status: GtmItemStatus.DRAFT, revision: 4 } };
        },
        // No project can be read: the ask falls back to a prompt to copy. A
        // refusal, which the app's query client does not retry: its 1s and 2s
        // retries of an outage outlast this test's wait on an idle host.
        "ProjectService.ListProjects": { error: new ConnectError("not allowed", Code.PermissionDenied) },
      });
      fireEvent.change(why(), { target: { value: "Too formal." } });
      const rewrite = screen.getByRole("button", { name: "Send back and ask for a rewrite" });
      fireEvent.click(rewrite);
      await waitFor(() => expect(toasts.error).toHaveBeenCalled());
      expect(screen.queryByLabelText("Prompt")).not.toBeInTheDocument();
      refuse = false;
      await waitFor(() => expect(rewrite).toBeEnabled());
      fireEvent.click(rewrite);
      const prompt = await screen.findByLabelText("Prompt");
      expect((prompt as HTMLTextAreaElement).value).toContain("item_id item-1");
      expect((prompt as HTMLTextAreaElement).value).toContain("What should change: Too formal.");
    });

    it.each([GtmItemStatus.DRAFT, GtmItemStatus.APPROVED, GtmItemStatus.PAUSED])("is not offered outside review (status %s)", async (status) => {
      renderGtm(<ItemDialog item={create(GtmItemSchema, { ...post, status })} onClose={() => {}} />, reads);
      await screen.findByText("Launch post");
      expect(screen.queryByRole("button", { name: /^Send back/ })).not.toBeInTheDocument();
    });
  });

  it("schedules an approved, dated post, and pauses; an approved email has no schedule", async () => {
    const dated = { scheduledAt: timestampFromDate(new Date(2026, 10, 30, 9)) };
    const approvedPost = create(GtmItemSchema, { ...post, ...dated, status: GtmItemStatus.APPROVED });
    const update = vi.fn(() => ({ item: approvedPost }));
    renderGtm(<ItemDialog item={approvedPost} onClose={() => {}} />, { ...reads, "GtmService.UpdateItem": update });
    fireEvent.click(await screen.findByRole("button", { name: "Mark scheduled" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ status: GtmItemStatus.SCHEDULED, expectedRevision: 3 })));
    fireEvent.click(screen.getByRole("button", { name: "Pause" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ status: GtmItemStatus.PAUSED })));
    cleanup();

    renderGtm(<ItemDialog item={create(GtmItemSchema, { ...email, ...dated, status: GtmItemStatus.APPROVED })} onClose={() => {}} />, reads);
    expect(await screen.findByRole("button", { name: "Pause" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Mark scheduled" })).not.toBeInTheDocument();
  });

  it("resumes a paused item as a draft", async () => {
    // The write's answer is the item it wrote: a draft, one revision on.
    const update = vi.fn(() => ({ item: create(GtmItemSchema, { ...post, status: GtmItemStatus.DRAFT, revision: 4 }) }));
    renderGtm(<ItemDialog item={create(GtmItemSchema, { ...post, status: GtmItemStatus.PAUSED })} onClose={() => {}} />, { ...reads, "GtmService.UpdateItem": update });
    fireEvent.click(await screen.findByRole("button", { name: "Resume as draft" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ status: GtmItemStatus.DRAFT })));
    // The drawer shows what the write made: a draft, which may be paused again but not resumed.
    expect(await screen.findByRole("button", { name: "Pause" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Resume as draft" })).not.toBeInTheDocument();
  });

  it("keeps a sent email read-only", async () => {
    renderGtm(<ItemDialog item={create(GtmItemSchema, { ...email, status: GtmItemStatus.SENT, sentBy: "Ada" })} onClose={() => {}} />, reads);
    expect(await screen.findByText(/read-only/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Pause" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /approve/i })).not.toBeInTheDocument();
  });

  it("shows the address a sent email went out from, and a note when Gmail did not send as the alias", async () => {
    renderGtm(<ItemDialog item={create(GtmItemSchema, { ...email, status: GtmItemStatus.SENT, sentBy: "Ada", sentFrom: "hello@example.com" })} onClose={() => {}} />, reads);
    expect(await screen.findByText("hello@example.com")).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-item-sent-note")).not.toBeInTheDocument();
    cleanup();

    const note = "sent from the primary address me@example.com, not the alias hello@example.com";
    renderGtm(<ItemDialog item={create(GtmItemSchema, { ...email, status: GtmItemStatus.SENT, sentFrom: "me@example.com", sentNote: note })} onClose={() => {}} />, reads);
    expect(await screen.findByTestId("gtm-item-sent-note")).toHaveTextContent(note);
    expect(screen.getByText("me@example.com")).toBeInTheDocument();
  });

  it("says why a refused change was refused", async () => {
    renderGtm(<ItemDialog item={email} onClose={() => {}} />, {
      ...reads,
      "GtmService.UpdateItem": { error: new ConnectError("the email is held while a send is in doubt", Code.FailedPrecondition) },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Pause" }));
    await waitFor(() => expect(toasts.warning).toHaveBeenCalledWith("This change isn't possible right now. The email is held while a send is in doubt."));
    expect(toasts.error).not.toHaveBeenCalled();
  });

  it("records where a hand-posted item went out, marking it published in one write", async () => {
    const approved = create(GtmItemSchema, { ...post, status: GtmItemStatus.APPROVED });
    const update = vi.fn(() => ({ item: { ...approved, status: GtmItemStatus.PUBLISHED } }));
    renderGtm(<ItemDialog item={approved} onClose={() => {}} />, { ...reads, "GtmService.UpdateItem": update });
    const step = await screen.findByTestId("gtm-manual-step");
    expect(within(step).getByText("Post by hand on Blog")).toBeInTheDocument();
    const mark = within(step).getByRole("button", { name: "Mark published" });
    expect(mark).toBeDisabled();
    fireEvent.change(within(step).getByLabelText("Where it went out"), { target: { value: "https://blog.example/launch" } });
    fireEvent.click(mark);
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(
      expect.objectContaining({ id: "item-1", expectedRevision: 3, status: GtmItemStatus.PUBLISHED, publishedUrl: "https://blog.example/launch" }),
    );
  });

  it("asks for approval before the manual step can be recorded", async () => {
    renderGtm(<ItemDialog item={post} onClose={() => {}} />, reads);
    const step = await screen.findByTestId("gtm-manual-step");
    expect(within(step).queryByRole("button", { name: "Mark published" })).not.toBeInTheDocument();
    expect(within(step).getByText(/Once it is approved/)).toBeInTheDocument();
  });

  describe("a post on a compose network (X)", () => {
    const xChannel = create(GtmChannelSchema, { id: "ch-x", orgId: TEST_ORG, key: "x", name: "X", mode: GtmChannelMode.MANUAL, composeNetwork: "x" });
    const xPost = create(GtmItemSchema, { ...post, id: "item-x", format: GtmItemFormat.SHORT_POST, channelId: "ch-x", title: "Ship note", bodyMd: "We shipped it & it works." });
    const xReads = { ...reads, "GtmService.ListChannels": { response: { channels: [blog, gmail, xChannel] } } };

    it("opens X's compose page prefilled, and records the pasted post link in one write", async () => {
      const approved = create(GtmItemSchema, { ...xPost, status: GtmItemStatus.APPROVED });
      const recorded = vi.fn((req: RecordItemPublicationRequest) => ({
        item: { ...approved, status: GtmItemStatus.PUBLISHED, publishedUrl: req.postUrl, revision: 4 },
        publication: create(GtmPublicationSchema, { id: "pub-1", source: GtmPublicationSource.COMPOSE, status: GtmPublicationStatus.PUBLISHED, integrationKind: "x" }),
      }));
      renderGtm(<ItemDialog item={approved} onClose={() => {}} />, { ...xReads, "GtmService.RecordItemPublication": (req: unknown) => recorded(req as RecordItemPublicationRequest) });
      const step = await screen.findByTestId("gtm-compose-step");
      expect(screen.queryByTestId("gtm-manual-step")).not.toBeInTheDocument();
      const open = within(step).getByRole("link", { name: /Open in X/ });
      expect(open).toHaveAttribute("href", "https://x.com/intent/tweet?text=We%20shipped%20it%20%26%20it%20works.");
      expect(open).toHaveAttribute("target", "_blank");
      expect(within(step).getByTestId("gtm-compose-length")).toHaveTextContent("About 25 of 280 characters");
      expect(within(step).queryByTestId("gtm-compose-warnings")).not.toBeInTheDocument();

      const record = within(step).getByRole("button", { name: "Record as published" });
      const field = within(step).getByLabelText("The post's link on X");
      fireEvent.change(field, { target: { value: "https://www.linkedin.com/feed/update/1" } });
      expect(record).toBeDisabled();
      expect(within(step).getByTestId("gtm-compose-url-hint")).toHaveTextContent("x.com or twitter.com");
      fireEvent.change(field, { target: { value: "https://x.com/me/status/123" } });
      fireEvent.click(record);
      await waitFor(() => expect(recorded).toHaveBeenCalled());
      expect(recorded).toHaveBeenCalledWith(
        expect.objectContaining({ orgId: TEST_ORG, id: "item-x", channelId: "ch-x", postUrl: "https://x.com/me/status/123", expectedRevision: 3 }),
      );
    });

    it("warns about a post over X's limit and still opens it whole", async () => {
      const long = create(GtmItemSchema, { ...xPost, status: GtmItemStatus.APPROVED, bodyMd: "a".repeat(300) });
      renderGtm(<ItemDialog item={long} onClose={() => {}} />, xReads);
      const step = await screen.findByTestId("gtm-compose-step");
      expect(within(step).getByTestId("gtm-compose-warnings")).toHaveTextContent("X allows 280 characters; this post has about 300");
      expect(within(step).getByRole("link", { name: /Open in X/ }).getAttribute("href")).toContain("a".repeat(300));
    });

    it("asks for approval before it can be opened", async () => {
      renderGtm(<ItemDialog item={xPost} onClose={() => {}} />, xReads);
      const step = await screen.findByTestId("gtm-compose-step");
      expect(within(step).queryByRole("link", { name: /Open in X/ })).not.toBeInTheDocument();
      expect(within(step).getByText(/Once it is approved, open it on X/)).toBeInTheDocument();
    });

    it("says a published post went out from X's compose page", async () => {
      const published = create(GtmItemSchema, {
        ...xPost,
        status: GtmItemStatus.PUBLISHED,
        publishedUrl: "https://x.com/me/status/123",
        latestPublication: create(GtmPublicationSchema, { source: GtmPublicationSource.COMPOSE, status: GtmPublicationStatus.PUBLISHED, integrationKind: "x" }),
      });
      renderGtm(<ItemDialog item={published} onClose={() => {}} />, { ...xReads, "GtmService.GetItem": { response: { item: published } } });
      expect(await screen.findByText("Published on X from its compose page.")).toBeInTheDocument();
      expect(screen.queryByTestId("gtm-compose-step")).not.toBeInTheDocument();
    });
  });

  describe("a held email (send in doubt)", () => {
    const held = create(GtmItemSchema, { ...email, status: GtmItemStatus.APPROVED, approvalHash: "sha256:abc", revision: 6 });

    it("is frozen, offering only the resolve", async () => {
      renderGtm(<ItemDialog item={held} onClose={() => {}} />, reads);
      expect(await screen.findByTestId("gtm-held-send")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Pause" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /^send/i })).not.toBeInTheDocument();
    });

    it("records it as sent with the Gmail message id a person found", async () => {
      const resolve = vi.fn(() => ({ item: { ...held, status: GtmItemStatus.SENT } }));
      renderGtm(<ItemDialog item={held} onClose={() => {}} />, { ...reads, "GtmService.ResolveItemSend": resolve });
      fireEvent.click(await screen.findByRole("button", { name: "It went out" }));
      fireEvent.change(await screen.findByLabelText("Gmail message id"), { target: { value: "18c2f00d" } });
      fireEvent.click(screen.getByRole("button", { name: "Record as sent" }));
      await waitFor(() => expect(resolve).toHaveBeenCalled());
      expect(resolve).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "item-2", approvalHash: "sha256:abc", gmailMessageId: "18c2f00d" }));
    });

    it("releases the hold when it did not go out, and shows an in-flight refusal in the dialog", async () => {
      const resolve = vi.fn(() => {
        throw new ConnectError("a send of this item may still be in progress; wait a few minutes, then check the sent mail in Gmail", Code.FailedPrecondition);
      });
      renderGtm(<ItemDialog item={held} onClose={() => {}} />, { ...reads, "GtmService.ResolveItemSend": resolve });
      fireEvent.click(await screen.findByRole("button", { name: "It did not go out" }));
      fireEvent.click(await screen.findByRole("button", { name: "Release the hold" }));
      expect(await screen.findByTestId("gtm-resolve-refusal")).toHaveTextContent("A send of this item may still be in progress");
      expect(resolve).toHaveBeenCalledWith(expect.objectContaining({ approvalHash: "sha256:abc" }));
      expect(((resolve.mock.calls[0] as unknown[])[0] as { gmailMessageId?: string }).gmailMessageId).toBeUndefined();
    });
  });

  describe("files", () => {
    const realFetch = globalThis.fetch;
    afterEach(() => {
      globalThis.fetch = realFetch;
    });

    it("upload in three steps: start, PUT with the required headers, confirm", async () => {
      const put = vi.fn(async () => new Response(null, { status: 200 }));
      globalThis.fetch = put as unknown as typeof fetch;
      const asset = create(GtmAssetSchema, { id: "as-1", orgId: TEST_ORG, itemId: "item-1", filename: "hero.png", status: GtmAssetStatus.PENDING });
      const start = vi.fn(() => ({ asset, uploadUrl: "https://bucket.example/gtm/org-1/as-1.upload?sig=x", requiredHeaders: { "content-type": "image/png" } }));
      const confirm = vi.fn(() => ({ asset: { ...asset, status: GtmAssetStatus.READY } }));
      renderGtm(<ItemDialog item={post} onClose={() => {}} />, { ...reads, "GtmService.CreateAssetUpload": start, "GtmService.ConfirmAssetUpload": confirm });
      const file = new File(["png-bytes"], "hero.png", { type: "image/png" });
      fireEvent.change(await screen.findByLabelText("Upload a file to assets"), { target: { files: [file] } });
      await waitFor(() => expect(confirm).toHaveBeenCalled());
      expect(start).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, target: { case: "itemId", value: "item-1" }, filename: "hero.png", contentType: "image/png", sizeBytes: 9n }));
      expect(put).toHaveBeenCalledWith("https://bucket.example/gtm/org-1/as-1.upload?sig=x", expect.objectContaining({ method: "PUT", headers: { "content-type": "image/png" }, body: file }));
      expect(confirm).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, assetId: "as-1" }));
    });

    it("refuse a file over 25 MB before asking to upload it", async () => {
      const start = vi.fn(() => ({}));
      renderGtm(<ItemDialog item={post} onClose={() => {}} />, { ...reads, "GtmService.CreateAssetUpload": start });
      const big = new File(["x"], "demo.mov", { type: "video/quicktime" });
      Object.defineProperty(big, "size", { value: 30 * 1024 * 1024 });
      fireEvent.change(await screen.findByLabelText("Upload a file to assets"), { target: { files: [big] } });
      await waitFor(() => expect(toasts.warning).toHaveBeenCalledWith("demo.mov is 30.0 MB. Files up to 25 MB can be uploaded."));
      expect(start).not.toHaveBeenCalled();
      expect(screen.getByLabelText("Upload a file to assets")).toHaveAttribute("tabindex", "-1");
    });

    it("say uploads are unavailable while storage is not set up", async () => {
      renderGtm(<ItemDialog item={post} onClose={() => {}} />, {
        ...reads,
        "GtmService.CreateAssetUpload": { error: new ConnectError("asset storage is not configured", Code.Unavailable) },
      });
      fireEvent.change(await screen.findByLabelText("Upload a file to assets"), { target: { files: [new File(["x"], "a.txt", { type: "text/plain" })] } });
      expect(await screen.findByTestId("gtm-assets-unavailable")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Upload" })).toBeDisabled();
      expect(toasts.error).not.toHaveBeenCalled();
    });

    it("download on a click: a fresh URL from GetAssetDownload, opened in a new tab; an image's thumbnail asks once", async () => {
      const png = create(GtmAssetSchema, { id: "as-3", orgId: TEST_ORG, itemId: "item-1", filename: "hero.png", contentType: "image/png", sizeBytes: 2048n, status: GtmAssetStatus.READY });
      let n = 0;
      const get = vi.fn(() => ({ downloadUrl: `https://bucket.example/hero.png?sig=${++n}` }));
      const tab = { opener: {} as unknown, location: { href: "" }, close: vi.fn() };
      const open = vi.spyOn(window, "open").mockReturnValue(tab as unknown as Window);
      try {
        const listAssets = vi.fn(() => ({ assets: [png] }));
        renderGtm(<ItemDialog item={post} onClose={() => {}} />, { ...reads, "GtmService.ListAssets": listAssets, "GtmService.GetAssetDownload": get });
        const img = await screen.findByRole("img", { name: "hero.png" });
        expect(img).toHaveAttribute("src", "https://bucket.example/hero.png?sig=1");
        expect(get).toHaveBeenCalledTimes(1);
        fireEvent.click(screen.getByRole("button", { name: "Download hero.png" }));
        await waitFor(() => expect(tab.location.href).toBe("https://bucket.example/hero.png?sig=2"));
        expect(open).toHaveBeenCalledWith("", "_blank");
        expect(tab.opener).toBeNull();
        expect(get).toHaveBeenLastCalledWith(expect.objectContaining({ orgId: TEST_ORG, assetId: "as-3" }));
        // Minting a URL refreshes nothing: the thumbnail and the download leave ListAssets read once.
        await new Promise((r) => setTimeout(r, 50));
        expect(listAssets).toHaveBeenCalledTimes(1);
      } finally {
        open.mockRestore();
      }
    });

    it("delete only after a confirm", async () => {
      const asset = create(GtmAssetSchema, { id: "as-2", orgId: TEST_ORG, itemId: "item-1", filename: "notes.txt", contentType: "text/plain", sizeBytes: 2048n, status: GtmAssetStatus.READY, source: GtmAssetSource.PERSON });
      const del = vi.fn(() => ({}));
      renderGtm(<ItemDialog item={post} onClose={() => {}} />, { ...reads, "GtmService.ListAssets": { response: { assets: [asset] } }, "GtmService.DeleteAsset": del });
      fireEvent.click(await screen.findByRole("button", { name: "Delete notes.txt" }));
      expect(del).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole("button", { name: "Delete" }));
      await waitFor(() => expect(del).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, assetId: "as-2" })));
    });
  });

  describe("a draft with template text left in it", () => {
    const markers = [
      create(GtmUnfinishedMarkerSchema, { kind: GtmUnfinishedMarkerKind.FOUNDER_PLACEHOLDER, field: "body_md", line: 1, text: "[FOUNDER: your name]" }),
      create(GtmUnfinishedMarkerSchema, {
        kind: GtmUnfinishedMarkerKind.REVIEW_NOTES,
        field: "body_md",
        line: 5,
        text: "## Review notes (delete this section before it goes out)",
      }),
    ];

    it("warns before approve, naming each marker and where, and offers no approve", async () => {
      const update = vi.fn(() => ({ item: post }));
      renderGtm(<ItemDialog item={create(GtmItemSchema, { ...post, unfinishedMarkers: markers })} onClose={() => {}} />, { ...reads, "GtmService.UpdateItem": update });
      const warning = await screen.findByTestId("gtm-item-unfinished");
      expect(warning).toHaveTextContent("Not ready to go out");
      expect(warning).toHaveTextContent("Placeholder [FOUNDER: your name] (body, line 1)");
      expect(warning).toHaveTextContent("Review notes ## Review notes (delete this section before it goes out) (body, line 5)");
      const approve = screen.getByRole("button", { name: "Approve: Launch post" });
      expect(approve).toBeDisabled();
      fireEvent.click(approve);
      expect(screen.queryByTestId("person-action-dialog-approve")).not.toBeInTheDocument();
      expect(update).not.toHaveBeenCalled();
    });

    it("offers no mail app send for an approved email that still has them", async () => {
      renderGtm(<ItemDialog item={create(GtmItemSchema, { ...email, status: GtmItemStatus.APPROVED, unfinishedMarkers: markers })} onClose={() => {}} />, reads);
      expect(await screen.findByTestId("gtm-item-unfinished")).toBeInTheDocument();
      expect(screen.queryByTestId("gtm-mail-app-step")).not.toBeInTheDocument();
    });

    it("hands an approved post that still has them to no network: nothing to open, copy or record", async () => {
      const xChannel = create(GtmChannelSchema, { id: "ch-x", orgId: TEST_ORG, key: "x", name: "X", mode: GtmChannelMode.MANUAL, composeNetwork: "x" });
      const approved = create(GtmItemSchema, { ...post, format: GtmItemFormat.SHORT_POST, channelId: "ch-x", status: GtmItemStatus.APPROVED, unfinishedMarkers: markers });
      renderGtm(<ItemDialog item={approved} onClose={() => {}} />, { ...reads, "GtmService.ListChannels": { response: { channels: [blog, gmail, xChannel] } } });
      const step = await screen.findByTestId("gtm-compose-step");
      expect(within(step).getByTestId("gtm-compose-unfinished")).toBeInTheDocument();
      expect(within(step).queryByRole("link", { name: /Open in X/ })).not.toBeInTheDocument();
      expect(within(step).queryByRole("button", { name: /Copy text/ })).not.toBeInTheDocument();
      expect(within(step).queryByRole("button", { name: "Record as published" })).not.toBeInTheDocument();
    });

    it("offers no Mark published on a manual channel while they are left", async () => {
      renderGtm(<ItemDialog item={create(GtmItemSchema, { ...post, status: GtmItemStatus.APPROVED, unfinishedMarkers: markers })} onClose={() => {}} />, reads);
      const step = await screen.findByTestId("gtm-manual-step");
      expect(within(step).getByTestId("gtm-manual-unfinished")).toBeInTheDocument();
      expect(within(step).queryByRole("button", { name: "Mark published" })).not.toBeInTheDocument();
    });

    it("shows no warning on a clean item, or one already out", async () => {
      renderGtm(<ItemDialog item={create(GtmItemSchema, { ...post, status: GtmItemStatus.PUBLISHED, unfinishedMarkers: markers })} onClose={() => {}} />, reads);
      expect(await screen.findByTestId("gtm-item-dialog")).toBeInTheDocument();
      expect(screen.queryByTestId("gtm-item-unfinished")).not.toBeInTheDocument();
      cleanup();
      renderGtm(<ItemDialog item={post} onClose={() => {}} />, reads);
      expect(await screen.findByRole("button", { name: "Approve: Launch post" })).toBeEnabled();
      expect(screen.queryByTestId("gtm-item-unfinished")).not.toBeInTheDocument();
    });
  });

  it("offers no approval once an item is out", async () => {
    renderGtm(<ItemDialog item={create(GtmItemSchema, { ...post, status: GtmItemStatus.PUBLISHED })} onClose={() => {}} />, reads);
    expect(await screen.findByTestId("gtm-item-dialog")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /approve/i })).not.toBeInTheDocument();
  });
});

describe("ItemDialog reads its item", () => {
  const at = (revision: number, extra = {}) => create(GtmItemSchema, { ...post, revision, ...extra });

  it("picks the newest revision of the read, the last write and the seed", () => {
    expect(newestItem(at(3), undefined, at(5))?.revision).toBe(5);
    expect(newestItem(at(4, { title: "read" }), at(4, { title: "saved" }))?.title).toBe("read");
    expect(newestItem(undefined, undefined, undefined)).toBeUndefined();
  });

  it("shows the seed while it is newer than what GetItem answers", async () => {
    renderGtm(<ItemDialog itemId="item-1" item={at(5, { title: "Seed title" })} onClose={() => {}} />, { ...reads, "GtmService.GetItem": { response: { item: at(3, { title: "Cached title" }) } } });
    expect(await screen.findByRole("heading", { name: "Seed title" })).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText("Cached title")).not.toBeInTheDocument());
  });

  it("says the item is gone on NotFound, even over a seed", async () => {
    renderGtm(<ItemDialog itemId="item-1" item={post} onClose={() => {}} />, { ...reads, "GtmService.GetItem": { error: new ConnectError("no", Code.NotFound) } });
    expect(await screen.findByTestId("gtm-item-not-found")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Item not found" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve: Launch post" })).not.toBeInTheDocument();
  });

  it("offers Try again when another error stops the read, and shows the item once it answers", async () => {
    let fail = true;
    const getItem = vi.fn(() => {
      if (fail) throw new ConnectError("boom", Code.Unavailable);
      return { item: post };
    });
    renderGtm(<ItemDialog itemId="item-1" onClose={() => {}} />, { ...reads, "GtmService.GetItem": getItem });
    const sheet = await screen.findByTestId("gtm-item-read-error");
    expect(screen.getByRole("heading", { name: "Couldn't load this item" })).toBeInTheDocument();
    fail = false;
    fireEvent.click(within(sheet).getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("heading", { name: "Launch post" })).toBeInTheDocument();
  });

  it("over a seed, a failed read is a notice with Try again, not a silent stale copy", async () => {
    renderGtm(<ItemDialog itemId="item-1" item={post} onClose={() => {}} />, { ...reads, "GtmService.GetItem": { error: new ConnectError("boom", Code.Unavailable) } });
    const notice = await screen.findByTestId("gtm-item-read-failed");
    expect(within(notice).getByRole("button", { name: "Try again" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Launch post" })).toBeInTheDocument();
  });

  it("shows what a save wrote at once, so an Approve right after goes on the new revision", async () => {
    // GetItem keeps answering revision 3 (the refetch has not landed): the save's own answer must win.
    const update = vi.fn((req: UpdateItemRequest) => ({ item: at(req.expectedRevision + 1, { title: req.title ?? post.title, status: req.status ?? post.status }) }));
    renderGtm(<ItemDialog itemId="item-1" item={post} onClose={() => {}} />, { ...reads, "GtmService.GetItem": { response: { item: post } }, "GtmService.UpdateItem": (req: unknown) => update(req as UpdateItemRequest) });
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Title"), { target: { value: "Saved title" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("heading", { name: "Saved title" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Launch post" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Approve: Saved title" }));
    fireEvent.click(await screen.findByRole("button", { name: "Approve" }));
    await waitFor(() => expect(update).toHaveBeenCalledTimes(2));
    expect(update.mock.calls[1]![0]).toMatchObject({ expectedRevision: 4, status: GtmItemStatus.APPROVED });
  });

  it("keeps the person's typing when the item changes elsewhere, says so, and starts again from the latest only after the conflict", async () => {
    let server = post;
    const update = vi.fn((req: UpdateItemRequest) => {
      if (req.expectedRevision !== server.revision) throw new ConnectError("revision moved", Code.Aborted);
      return { item: (server = at(server.revision + 1, { title: req.title ?? server.title })) };
    });
    const { queryClient } = renderGtm(<ItemDialog itemId="item-1" item={post} onClose={() => {}} />, { ...reads, "GtmService.GetItem": () => ({ item: server }), "GtmService.UpdateItem": (req: unknown) => update(req as UpdateItemRequest) });
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Title"), { target: { value: "My title" } });

    // A teammate's edit lands, and a background refetch brings it in.
    server = at(4, { title: "Their title" });
    await queryClient.invalidateQueries();
    expect(await screen.findByTestId("gtm-item-edit-moved")).toHaveTextContent("Changed since you opened it: reload to see the latest");
    expect(screen.getByLabelText("Title")).toHaveValue("My title");

    // Saving as it is goes on the revision it started from, is refused, and the editor starts again from the latest.
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(toasts.warning).toHaveBeenCalledWith(REVISION_CONFLICT_MESSAGE));
    expect(update.mock.calls[0]![0]).toMatchObject({ expectedRevision: 3 });
    await waitFor(() => expect(screen.getByLabelText("Title")).toHaveValue("Their title"));
    expect(screen.queryByTestId("gtm-item-edit-moved")).not.toBeInTheDocument();
  });

  it("Reload drops the person's typing and opens the latest version", async () => {
    let server = post;
    const { queryClient } = renderGtm(<ItemDialog itemId="item-1" item={post} onClose={() => {}} />, { ...reads, "GtmService.GetItem": () => ({ item: server }) });
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Title"), { target: { value: "My title" } });
    server = at(4, { title: "Their title" });
    await queryClient.invalidateQueries();
    const notice = await screen.findByTestId("gtm-item-edit-moved");
    fireEvent.click(within(notice).getByRole("button", { name: "Reload" }));
    await waitFor(() => expect(screen.getByLabelText("Title")).toHaveValue("Their title"));
    expect(screen.queryByTestId("gtm-item-edit-moved")).not.toBeInTheDocument();
  });

  it("follows a change elsewhere while the editor holds nothing typed", async () => {
    let server = post;
    const { queryClient } = renderGtm(<ItemDialog itemId="item-1" item={post} onClose={() => {}} />, { ...reads, "GtmService.GetItem": () => ({ item: server }) });
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    server = at(4, { title: "Their title" });
    await queryClient.invalidateQueries();
    await waitFor(() => expect(screen.getByLabelText("Title")).toHaveValue("Their title"));
    expect(screen.queryByTestId("gtm-item-edit-moved")).not.toBeInTheDocument();
  });
});
