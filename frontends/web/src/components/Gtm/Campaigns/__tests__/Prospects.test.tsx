// Copyright (c) 2026 Reliant Labs

/**
 * A campaign's Prospects tab over GtmService (a mock transport): the table
 * (account, contact, segment, status, last item, Suppressed), the bulk moves a
 * person makes (set a status on each picked contact's revision, add them to
 * another campaign, ask an agent to research them), the CSV import (checked
 * here before it is sent, then each refused row shown), and deleting a
 * contact with its Suppress option and the held-items notice.
 */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { GtmCampaignSchema, GtmCampaignStatus, GtmItemFormat, GtmItemSchema, GtmItemStatus } from "@/gen/reliant/v1/gtm_pb";
import {
  GtmCampaignContactSchema,
  GtmContactSchema,
  GtmProspectImportRowSchema,
  GtmProspectOutcome,
  GtmProspectStatus,
  type AddContactsToCampaignRequest,
  type DeleteContactRequest,
  type ImportContactsCSVRequest,
  type SetCampaignContactStatusRequest,
} from "@/gen/reliant/v1/gtm_prospects_pb";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { CSV_MAX_ROWS, parseCsv, previewCsv, ProspectsPanel, RESEARCH_CHAT_OPENED } from "../Prospects";

const toasts = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn(), info: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));
vi.mock("@/store/projectStore", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/store/projectStore")>();
  return { ...actual, useProjectStore: Object.assign(() => null, { getState: () => ({ currentProject: { id: "p1", name: "site" } }) }) };
});
vi.mock("@/store/openChat", () => ({ openNewChat: vi.fn(async () => {}) }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  useComposerHandoffStore.setState({ pending: null });
});

const campaign = create(GtmCampaignSchema, { id: "cmp-1", orgId: TEST_ORG, name: "Weekly Box launch", status: GtmCampaignStatus.ACTIVE, revision: 3 });
const other = create(GtmCampaignSchema, { id: "cmp-2", orgId: TEST_ORG, name: "Tasting Club", status: GtmCampaignStatus.DRAFT, revision: 1 });
const contact = (id: string, name: string, status: GtmProspectStatus, extra: Record<string, unknown> = {}, link: Record<string, unknown> = {}) =>
  create(GtmContactSchema, {
    id, orgId: TEST_ORG, name, email: `${id}@example.com`, title: "Owner", segment: "independent-cafes", accountName: `${name}'s Café`, accountDomain: "example.com", revision: 1,
    campaign: create(GtmCampaignContactSchema, { orgId: TEST_ORG, campaignId: "cmp-1", contactId: id, status, revision: 2, ...link }),
    ...extra,
  });
const ana = contact("ana", "Ana Reyes", GtmProspectStatus.SENT, {}, { lastItemId: "item-1" });
const ben = contact("ben", "Ben Ito", GtmProspectStatus.NEW, { suppressed: true });
const cy = contact("cy", "Cy Moreau", GtmProspectStatus.NOT_A_FIT, { segment: "offices" }, { statusReason: "Has an in-house roaster." });
const outsider = create(GtmContactSchema, { id: "dee", orgId: TEST_ORG, name: "Dee Lund", email: "dee@example.com", accountName: "Lund & Co", revision: 1 });

const reads = (over: Record<string, unknown> = {}) => ({
  "GtmService.ListContacts": (req: unknown) => ({ contacts: (req as { campaignId?: string }).campaignId ? [ana, ben, cy] : [ana, ben, cy, outsider] }),
  "GtmService.ListItems": { response: { items: [create(GtmItemSchema, { id: "item-1", orgId: TEST_ORG, title: "Your first box ships this week", format: GtmItemFormat.EMAIL, status: GtmItemStatus.SENT })] } },
  "GtmService.ListCampaigns": { response: { campaigns: [campaign, other] } },
  "DaemonRegistryService.ListDaemons": { response: { daemons: [{ daemonId: "d1", status: DaemonStatus.ACTIVE }] } },
  ...over,
});
const render = (over: Record<string, unknown> = {}) => renderGtm(<ProspectsPanel campaign={campaign} />, reads(over), { path: "/gtm/campaigns/cmp-1?tab=prospects", routePath: "/gtm/campaigns/$campaignId" });
const row = async (name: string) => (await screen.findByRole("checkbox", { name: `Pick ${name}` })).closest("tr")!;

describe("the CSV checks", () => {
  it("parses quoted fields, doubled quotes and CRLF, and refuses a stray quote", () => {
    expect(parseCsv('name,notes\r\n"Reyes, Ana","said ""yes"""\n').rows).toEqual([["name", "notes"], ["Reyes, Ana", 'said "yes"']]);
    expect(parseCsv('name\nAn"a\n').error).toMatch(/quote/);
    expect(parseCsv('name\n"Ana\n').error).toMatch(/never closed/);
  });

  it("says what would refuse a file whole: unknown or repeated columns, a ragged row, no rows, too many", () => {
    expect(previewCsv("email,name\na@x.example,Ana").problems).toEqual([]);
    expect(previewCsv("email,phone\na@x.example,1").problems[0]).toMatch(/Unknown column: phone/);
    expect(previewCsv("email,email\na@x.example,b@x.example").problems).toContain("Repeated column: email.");
    expect(previewCsv("email,name\na@x.example").problems).toContain("Line 2 has 1 fields, not 2.");
    expect(previewCsv("email,name").problems).toContain("No data rows.");
    expect(previewCsv("title\nOwner").problems).toContain("Needs an email or a name column.");
    const big = ["email", ...Array.from({ length: CSV_MAX_ROWS + 1 }, (_, i) => `p${i}@x.example`)].join("\n");
    expect(previewCsv(big).problems).toContain(`${CSV_MAX_ROWS + 1} rows: at most ${CSV_MAX_ROWS} in one import.`);
  });
});

describe("ProspectsPanel", () => {
  it("lists each prospect with account, segment, status, last item and a Suppressed badge", async () => {
    render();
    const a = await row("Ana Reyes");
    expect(within(a).getByText("Ana Reyes's Café")).toBeInTheDocument();
    expect(within(a).getByText("Sent")).toBeInTheDocument();
    expect(await within(a).findByRole("button", { name: "Your first box ships this week" })).toBeInTheDocument();
    const b = await row("Ben Ito");
    expect(within(b).getByText("Suppressed")).toBeInTheDocument();
    expect(within(b).getByText("None yet")).toBeInTheDocument();
    const c = await row("Cy Moreau");
    expect(within(c).getByText("Not a fit")).toBeInTheDocument();
    expect(within(c).getByText("Has an in-house roaster.")).toBeInTheDocument();
    expect(within(c).getByText("offices")).toBeInTheDocument();
    expect(within(a).queryByText("Suppressed")).not.toBeInTheDocument();
  });

  it("sets the picked prospects' status, each on its revision, skipping one already there", async () => {
    const set = vi.fn((req: SetCampaignContactStatusRequest) => ({ campaignContact: create(GtmCampaignContactSchema, { contactId: req.contactId, status: req.status, revision: 3 }) }));
    render({ "GtmService.SetCampaignContactStatus": (req: unknown) => set(req as SetCampaignContactStatusRequest) });
    fireEvent.click(await screen.findByRole("checkbox", { name: "Pick Ana Reyes" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick Cy Moreau" }));
    expect(screen.getByText("2 picked")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Set status" }));
    // A person sets only the statuses that do not follow the items.
    const items = (await screen.findAllByRole("menuitem")).map((m) => m.textContent);
    expect(items).toEqual(["New", "Researched", "Meeting", "Not a fit"]);
    fireEvent.click(screen.getByRole("menuitem", { name: "Not a fit" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("1 already at Not a fit: left as they are.")).toBeInTheDocument();
    fireEvent.change(within(dialog).getByLabelText("Reason"), { target: { value: " Wrong city. " } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Set status" }));
    await waitFor(() => expect(set).toHaveBeenCalledTimes(1));
    expect(set.mock.calls[0]![0]).toMatchObject({ orgId: TEST_ORG, campaignId: "cmp-1", contactId: "ana", expectedRevision: 2, status: GtmProspectStatus.NOT_A_FIT, reason: "Wrong city." });
    await waitFor(() => expect(toasts.success).toHaveBeenCalledWith("1 set to Not a fit"));
  });

  it("adds the picked prospects to another campaign", async () => {
    const add = vi.fn((_: AddContactsToCampaignRequest) => ({ added: [create(GtmCampaignContactSchema, { contactId: "ana" })], alreadyInCampaign: 1 }));
    render({ "GtmService.AddContactsToCampaign": (req: unknown) => add(req as AddContactsToCampaignRequest) });
    fireEvent.click(await screen.findByRole("checkbox", { name: "Pick Ana Reyes" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick Ben Ito" }));
    const trigger = screen.getByRole("button", { name: "Add to campaign" });
    await waitFor(() => expect(trigger).toBeEnabled());
    fireEvent.click(trigger);
    const items = await screen.findAllByRole("menuitem");
    expect(items.map((m) => m.textContent)).toEqual(["Tasting Club"]);
    fireEvent.click(items[0]!);
    await waitFor(() => expect(add).toHaveBeenCalledWith(expect.objectContaining({ campaignId: "cmp-2", contactIds: ["ana", "ben"] })));
    await waitFor(() => expect(toasts.success).toHaveBeenCalledWith("1 added to Tasting Club; 1 already in it"));
  });

  it("asks an agent to research the picked prospects in a new chat, unsent", async () => {
    render();
    fireEvent.click(await screen.findByRole("checkbox", { name: "Pick Ana Reyes" }));
    fireEvent.click(screen.getByRole("button", { name: "Ask agent to research" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    const text = useComposerHandoffStore.getState().pending?.text ?? "";
    for (const part of ['"Weekly Box launch" (campaign_id cmp-1)', "- Ana Reyes at Ana Reyes's Café (contact_id ana)", "set_gtm_prospect_status", "Draft nothing and send nothing"]) {
      expect(text).toContain(part);
    }
    expect(text).not.toContain("Ben Ito");
    expect(toasts.info).toHaveBeenCalledWith(RESEARCH_CHAT_OPENED);
  });

  it("adds the org's other contacts to this campaign", async () => {
    const add = vi.fn((_: AddContactsToCampaignRequest) => ({ added: [create(GtmCampaignContactSchema, { contactId: "dee" })], alreadyInCampaign: 0 }));
    render({ "GtmService.AddContactsToCampaign": (req: unknown) => add(req as AddContactsToCampaignRequest) });
    fireEvent.click(await screen.findByRole("button", { name: "Add contacts" }));
    const list = await screen.findByRole("list", { name: "Contacts not in this campaign" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(1);
    fireEvent.click(within(list).getByRole("checkbox"));
    fireEvent.click(screen.getByRole("button", { name: "Add 1" }));
    await waitFor(() => expect(add).toHaveBeenCalledWith(expect.objectContaining({ campaignId: "cmp-1", contactIds: ["dee"] })));
  });

  it("previews a CSV, refuses a malformed one before sending, and shows each refused row after the import", async () => {
    const run = vi.fn((_: ImportContactsCSVRequest) => ({
      rows: [
        create(GtmProspectImportRowSchema, { line: 2, outcome: GtmProspectOutcome.CREATED, contactId: "n1" }),
        create(GtmProspectImportRowSchema, { line: 3, outcome: GtmProspectOutcome.FAILED, error: "email: a bare email address" }),
        create(GtmProspectImportRowSchema, { line: 4, outcome: GtmProspectOutcome.UNCHANGED, contactId: "ben", suppressed: true }),
      ],
      created: 1, unchanged: 1, failed: 1,
    }));
    render({ "GtmService.ImportContactsCSV": (req: unknown) => run(req as ImportContactsCSVRequest) });
    fireEvent.click(await screen.findByRole("button", { name: "Import CSV" }));
    const dialog = await screen.findByRole("dialog");
    const csvBox = within(dialog).getByLabelText("CSV");
    fireEvent.change(csvBox, { target: { value: "email,phone\na@x.example,1" } });
    expect(within(dialog).getByTestId("gtm-import-problems")).toHaveTextContent("Unknown column: phone");
    expect(within(dialog).getByRole("button", { name: "Import 1 row" })).toBeDisabled();

    const csv = "email,name,company\nzoe@x.example,Zoe Park,New Roast\nnope,Bad Row,\nben@example.com,Ben Ito,";
    fireEvent.change(csvBox, { target: { value: csv } });
    expect(within(dialog).getByText("3 rows to import:")).toBeInTheDocument();
    expect(within(dialog).getByText("Zoe Park")).toBeInTheDocument();
    fireEvent.change(within(dialog).getByLabelText("Default segment"), { target: { value: "independent-cafes" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Import 3 rows" }));
    await waitFor(() => expect(run).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, csv, campaignId: "cmp-1", segment: "independent-cafes" })));
    const result = await within(dialog).findByTestId("gtm-import-result");
    expect(result).toHaveTextContent("1 created, 0 updated, 1 unchanged, 1 refused. 1 is on the suppression list and will not be written to.");
    expect(within(within(result).getByTestId("gtm-import-failed")).getByText("email: a bare email address")).toBeInTheDocument();
    expect(within(result).getByText("Line 3")).toBeInTheDocument();
  });

  it("deletes a contact, suppressing its address when asked", async () => {
    const del = vi.fn((req: DeleteContactRequest) => ({ suppressedEntry: req.suppress ? "ana@example.com" : "", heldItemIds: [] }));
    render({ "GtmService.DeleteContact": (req: unknown) => del(req as DeleteContactRequest) });
    fireEvent.click(await screen.findByRole("button", { name: "Delete Ana Reyes" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("checkbox"));
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(del).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "ana", suppress: true })));
    await waitFor(() => expect(toasts.success).toHaveBeenCalledWith("Deleted, and ana@example.com suppressed"));
  });

  it("says which held items still name a deleted contact's address, and that it was suppressed", async () => {
    render({ "GtmService.DeleteContact": { response: { suppressedEntry: "ana@example.com", heldItemIds: ["item-9", "item-10"] } } });
    fireEvent.click(await screen.findByRole("button", { name: "Delete Ana Reyes" }));
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Delete" }));
    const notice = await screen.findByTestId("gtm-delete-held");
    expect(notice).toHaveTextContent("2 items held by a send in doubt still name this address, so it was suppressed (ana@example.com)");
    expect(notice).toHaveTextContent("Resolve each send, then edit or pause the item.");
    expect(toasts.success).not.toHaveBeenCalled();
  });
});
