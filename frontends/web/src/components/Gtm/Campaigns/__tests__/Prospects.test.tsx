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
import { Code, ConnectError } from "@connectrpc/connect";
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
  GtmWorkAttemptSchema,
  GtmWorkState,
  GtmWorkSubjectKind,
  type AddContactsToCampaignRequest,
  type DeleteContactRequest,
  type ResetWorkAttemptRequest,
  type ImportContactsCSVRequest,
  type SetCampaignContactStatusRequest,
} from "@/gen/reliant/v1/gtm_prospects_pb";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { CSV_MAX_BYTES, CSV_MAX_ROWS, parseCsv, previewCsv, ProspectsPanel, refusedRowMessage, RESEARCH_CHAT_OPENED, segmentLabel, utf8Bytes } from "../Prospects";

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
const row = async (name: string) => (await screen.findByRole("checkbox", { name: `Select ${name}` })).closest("tr")!;

describe("the words a person reads", () => {
  it("shows a segment slug as words, unless a label is known", () => {
    expect(segmentLabel("independent-cafes")).toBe("Independent cafes");
    expect(segmentLabel("ml_leads")).toBe("Ml leads");
    expect(segmentLabel("offices")).toBe("Offices");
    expect(segmentLabel("offices", new Map([["offices", "Office managers"]]))).toBe("Office managers");
  });

  it("says a refused email in words, with the value when it is known", () => {
    expect(refusedRowMessage("email: a bare email address", "bob@")).toBe('Not a valid email address: "bob@"');
    expect(refusedRowMessage("email: a bare email address", undefined)).toBe("Not a valid email address");
    expect(refusedRowMessage("segment: a slug: lower-case letters, digits and dashes", "a@x.example")).toBe("segment: a slug: lower-case letters, digits and dashes");
  });
});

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

  it("refuses text after a closing quote and a bare quote, as Go's encoding/csv does", () => {
    expect(parseCsv('name\n"Ana"x\n').error).toBe('Line 2: text after a closing quote. Quote the whole field and double each quote inside it ("").');
    expect(parseCsv('name,notes\n"Ana" ,x\n').error).toMatch(/^Line 2: text after a closing quote/);
    expect(parseCsv('name\n "Ana"\n').error).toMatch(/^Line 2: a quote inside a field that does not start with one/);
    // What Go accepts: a closing quote before a comma, a newline, \r\n or the end.
    expect(parseCsv('name,notes\n"Ana","x"\r\n"Ben",""\n"Cy","y"').rows).toEqual([["name", "notes"], ["Ana", "x"], ["Ben", ""], ["Cy", "y"]]);
  });

  it("counts lines as they sit in the file: a quoted newline and an empty line move the rows below", () => {
    const parsed = parseCsv('name,notes\nAna,"one\ntwo"\n\nBen,x\r\n');
    expect(parsed.rows).toEqual([["name", "notes"], ["Ana", "one\ntwo"], ["Ben", "x"]]);
    expect(parsed.lines).toEqual([1, 2, 5]);
    expect(previewCsv('name,notes\nAna,"a\nb"\nBen\n').problems).toContain("Line 4 has 1 fields, not 2.");
    expect(parseCsv('name,notes\nAna,"a\nb"x\n').error).toMatch(/^Line 3: text after a closing quote/);
    // Go names the last line that has text in it.
    expect(parseCsv('name,notes\nAna,"a\nb\n').error).toBe("Line 3: a quoted field is never closed.");
    expect(parseCsv('name\n"Ana').error).toBe("Line 2: a quoted field is never closed.");
    // A line of spaces is a row, not an empty line; a lone \r is text, and one at the very end is dropped.
    expect(parseCsv("name\n \nAna\rB\r").rows).toEqual([["name"], [" "], ["Ana\rB"]]);
  });

  it("checks the 2 MB cap in UTF-8 bytes, as the server measures it", () => {
    expect(utf8Bytes("é😀a")).toBe(7);
    expect(previewCsv(`email\n${"a".repeat(CSV_MAX_BYTES - 6)}`).problems).toEqual([]);
    expect(previewCsv(`email\n${"a".repeat(CSV_MAX_BYTES - 5)}`).problems).toEqual(["The file is 2.0 MB: at most 2 MB (2,000,000 bytes) in one import."]);
    // Fewer characters than the cap, more bytes.
    expect(previewCsv(`name\n${"é".repeat(CSV_MAX_BYTES / 2)}`).problems[0]).toMatch(/at most 2 MB/);
  });

  it("says which rows have no email or name: refused alone, the rest still import", () => {
    const p = previewCsv("email,name,title\na@x.example,,\n,,Owner\n, ,CEO\n,Ana,");
    expect(p.problems).toEqual([]);
    expect(p.warnings).toEqual(["Lines 3 and 4 have no email or name: those rows will be refused, and the rest imported."]);
    expect(previewCsv("name,title\n,Owner").warnings).toEqual(["Line 2 has no email or name: that row will be refused, and the rest imported."]);
    // An empty line is skipped, not a row without a name.
    expect(previewCsv("name\n\n\nAna\n")).toMatchObject({ rows: [["Ana"]], lines: [4], warnings: [], problems: [] });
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
    // A segment reads as words; its slug stays in the title.
    expect(within(c).getByText("Offices")).toHaveAttribute("title", "offices");
    expect(within(a).getByText("Independent cafes")).toBeInTheDocument();
    expect(within(a).queryByText("Suppressed")).not.toBeInTheDocument();
  });

  it("sets the picked prospects' status, each on its revision, skipping one already there", async () => {
    const set = vi.fn((req: SetCampaignContactStatusRequest) => ({ campaignContact: create(GtmCampaignContactSchema, { contactId: req.contactId, status: req.status, revision: 3 }) }));
    render({ "GtmService.SetCampaignContactStatus": (req: unknown) => set(req as SetCampaignContactStatusRequest) });
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select Ana Reyes" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select Cy Moreau" }));
    expect(screen.getByText("2 selected")).toBeInTheDocument();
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
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select Ana Reyes" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select Ben Ito" }));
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
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select Ana Reyes" }));
    fireEvent.click(screen.getByRole("button", { name: "Ask agent to research" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    const text = useComposerHandoffStore.getState().pending?.text ?? "";
    for (const part of ['"Weekly Box launch" (campaign_id cmp-1)', '- contact_id ana ("Ana Reyes")', "set_gtm_prospect_status", "Draft nothing and send nothing"]) {
      expect(text).toContain(part);
    }
    // The company is untrusted and left out: the agent reads it from the record.
    expect(text).not.toContain("Ana Reyes's Café");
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
    // The server's field error reads as words, naming the value sent on that line.
    expect(within(within(result).getByTestId("gtm-import-failed")).getByText('Not a valid email address: "nope"')).toBeInTheDocument();
    expect(result).not.toHaveTextContent("a bare email address");
    expect(within(result).getByText("Line 3")).toBeInTheDocument();
  });

  it("shows what the workflows remember about a contact, and lets a person unblock one", async () => {
    const blocked = create(GtmWorkAttemptSchema, { workflowKey: "teardown-outreach", subjectKind: GtmWorkSubjectKind.CONTACT, subjectId: "ana", state: GtmWorkState.BLOCKED, attempts: 3, lastError: "no public site" });
    const failed = create(GtmWorkAttemptSchema, { workflowKey: "follow-up-sender", subjectKind: GtmWorkSubjectKind.CONTACT, subjectId: "ana", state: GtmWorkState.FAILED, attempts: 2 });
    const done = create(GtmWorkAttemptSchema, { workflowKey: "rebuild-outreach", subjectKind: GtmWorkSubjectKind.CONTACT, subjectId: "ana", state: GtmWorkState.DONE });
    const remembered = { ...ana, workAttempts: [blocked, failed, done], sourceRefDuplicateOf: "ana-0" };
    const reset = vi.fn((_: ResetWorkAttemptRequest) => ({}));
    render({
      "GtmService.ListContacts": () => ({ contacts: [remembered, ben] }),
      "GtmService.ResetWorkAttempt": (req: unknown) => reset(req as ResetWorkAttemptRequest),
    });
    const r = await row("Ana Reyes");
    expect(within(r).getByText("Teardown outreach: blocked")).toBeInTheDocument();
    expect(within(r).getByText("Follow up sender: tried 2×")).toBeInTheDocument();
    expect(within(r).queryByText(/Rebuild outreach/)).not.toBeInTheDocument();
    expect(within(r).getByText("Possible duplicate")).toBeInTheDocument();
    expect(within(await row("Ben Ito")).queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
    fireEvent.click(within(r).getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(reset).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, workflowKey: "teardown-outreach", subjectKind: GtmWorkSubjectKind.CONTACT, subjectId: "ana" })),
    );
    await waitFor(() => expect(toasts.success).toHaveBeenCalledWith("Teardown outreach may try Ana Reyes again"));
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

  it("says the held items keep a deleted contact's address, and that it was suppressed", async () => {
    render({ "GtmService.DeleteContact": { response: { suppressedEntry: "ana@example.com", heldItemIds: ["item-9", "item-10"] } } });
    fireEvent.click(await screen.findByRole("button", { name: "Delete Ana Reyes" }));
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Delete" }));
    const notice = await screen.findByTestId("gtm-delete-held");
    expect(notice).toHaveTextContent("2 items held by a send in doubt keep this address: a held item is frozen until its send is resolved, so the address was not taken off them.");
    expect(notice).toHaveTextContent("It was suppressed instead (ana@example.com), so none of them can send to it. Resolve each send, then edit or pause the item.");
    expect(toasts.success).not.toHaveBeenCalled();
  });

  it("says before deleting that a held item keeps the address", async () => {
    render();
    fireEvent.click(await screen.findByRole("button", { name: "Delete Ana Reyes" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("except one held by a send in doubt: a held item is frozen and keeps the address, so then the address is suppressed whatever you pick here.");
  });

  it("lists each held item by its title, and opens it", async () => {
    const getItem = vi.fn((req: { id: string }) => ({
      item: create(GtmItemSchema, { id: req.id, orgId: TEST_ORG, title: req.id === "item-9" ? "Held email one" : "Held email two", format: GtmItemFormat.EMAIL, status: GtmItemStatus.APPROVED }),
    }));
    render({
      "GtmService.DeleteContact": { response: { suppressedEntry: "ana@example.com", heldItemIds: ["item-9", "item-10"] } },
      "GtmService.GetItem": (req: unknown) => getItem(req as { id: string }),
    });
    fireEvent.click(await screen.findByRole("button", { name: "Delete Ana Reyes" }));
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Delete" }));
    const list = await screen.findByRole("list", { name: "Held items" });
    expect(await within(list).findByRole("button", { name: "Held email one" })).toBeInTheDocument();
    expect(await within(list).findByRole("button", { name: "Held email two" })).toBeInTheDocument();
    fireEvent.click(within(list).getByRole("button", { name: "Held email two" }));
    // The item opens over the delete dialog, which stays underneath.
    await waitFor(() => expect(screen.getAllByRole("dialog", { hidden: true })).toHaveLength(2));
    const top = screen.getByRole("dialog");
    expect(within(top).queryByRole("list", { name: "Held items" })).not.toBeInTheDocument();
    expect(getItem).toHaveBeenCalledWith(expect.objectContaining({ id: "item-10" }));
  });

  it("names each prospect a bulk status change could not set, keeps them picked and the dialog open", async () => {
    const set = vi.fn((req: SetCampaignContactStatusRequest) => {
      if (req.contactId === "ben") throw new ConnectError("a suppressed contact is not moved", Code.FailedPrecondition);
      if (req.contactId === "cy") throw new ConnectError("revision moved", Code.Aborted);
      return { campaignContact: create(GtmCampaignContactSchema, { contactId: req.contactId, status: req.status, revision: 3 }) };
    });
    render({ "GtmService.SetCampaignContactStatus": (req: unknown) => set(req as SetCampaignContactStatusRequest) });
    for (const name of ["Ana Reyes", "Ben Ito", "Cy Moreau"]) fireEvent.click(await screen.findByRole("checkbox", { name: `Select ${name}` }));
    fireEvent.click(screen.getByRole("button", { name: "Set status" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Researched" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Set status" }));
    const failed = await within(dialog).findByTestId("gtm-status-failed");
    expect(set).toHaveBeenCalledTimes(3);
    expect(failed).toHaveTextContent("2 prospects were not set to Researched; they are still selected:");
    const lines = within(within(failed).getByRole("list", { name: "Not set" })).getAllByRole("listitem").map((li) => li.textContent);
    expect(lines).toEqual([
      "Ben Ito: This change isn't possible right now. A suppressed contact is not moved.",
      "Cy Moreau: It changed since this page read it: try again on the current version.",
    ]);
    expect(toasts.success).toHaveBeenCalledWith("1 set to Researched");
    expect(screen.getByRole("dialog")).toBe(dialog);
    // The page sits inert behind the open dialog.
    expect(screen.getByRole("checkbox", { name: "Select Ana Reyes", hidden: true })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select Ben Ito", hidden: true })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select Cy Moreau", hidden: true })).toBeChecked();
    expect(screen.getByText("2 selected")).toBeInTheDocument();
  });

  it("holds a retry until the prospects are read again after a partial failure", async () => {
    let reads = 0;
    let release = () => {};
    const reread = new Promise<void>((resolve) => (release = resolve));
    render({
      // The first read answers at once; the re-read after the failure waits for release().
      "GtmService.ListContacts": async () => {
        if (reads++ > 0) await reread;
        return { contacts: [ana, ben] };
      },
      "GtmService.SetCampaignContactStatus": () => {
        throw new ConnectError("revision moved", Code.Aborted);
      },
    });
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select Ben Ito" }));
    fireEvent.click(screen.getByRole("button", { name: "Set status" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Meeting" }));
    const dialog = await screen.findByRole("dialog");
    const retry = within(dialog).getByRole("button", { name: "Set status" });
    fireEvent.click(retry);
    await within(dialog).findByTestId("gtm-status-failed");
    expect(retry).toBeDisabled();
    release();
    await waitFor(() => expect(retry).toBeEnabled());
  });

  it("closes and clears the picks when every prospect is set", async () => {
    render({ "GtmService.SetCampaignContactStatus": (req: unknown) => ({ campaignContact: create(GtmCampaignContactSchema, { contactId: (req as SetCampaignContactStatusRequest).contactId, revision: 3 }) }) });
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select Ben Ito" }));
    fireEvent.click(screen.getByRole("button", { name: "Set status" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Meeting" }));
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Set status" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.getByRole("checkbox", { name: "Select Ben Ito" })).not.toBeChecked();
  });

  it("counts only prospects in this campaign as already at the status", async () => {
    // A row the list returned without its campaign link is not "already" anywhere.
    const loose = create(GtmContactSchema, { id: "eve", orgId: TEST_ORG, name: "Eve Moss", email: "eve@example.com", revision: 1 });
    render({ "GtmService.ListContacts": () => ({ contacts: [ana, cy, loose] }) });
    for (const name of ["Ana Reyes", "Cy Moreau", "Eve Moss"]) fireEvent.click(await screen.findByRole("checkbox", { name: `Select ${name}` }));
    fireEvent.click(screen.getByRole("button", { name: "Set status" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Not a fit" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("1 already at Not a fit: left as they are.")).toBeInTheDocument();
    expect(within(dialog).getByText("1 not in this campaign: left out.")).toBeInTheDocument();
  });

  it("gives the pick-all box a fixed name, and shows it mixed when some are picked", async () => {
    render();
    await screen.findByRole("checkbox", { name: "Select Ana Reyes" });
    const all = screen.getByRole("checkbox", { name: "Select all shown prospects" });
    expect(all).not.toBeChecked();
    expect(all).not.toBePartiallyChecked();
    fireEvent.click(screen.getByRole("checkbox", { name: "Select Ana Reyes" }));
    expect(screen.getByRole("checkbox", { name: "Select all shown prospects" })).toBe(all);
    expect(all).toBePartiallyChecked();
    // The native box says mixed by its indeterminate state alone, never an aria-checked that could disagree.
    expect(all).not.toHaveAttribute("aria-checked");
    expect((all as HTMLInputElement).indeterminate).toBe(true);
    expect(screen.getByText("1 selected")).toBeInTheDocument();
    fireEvent.click(all);
    expect(all).toBeChecked();
    expect(all).not.toBePartiallyChecked();
    expect((all as HTMLInputElement).indeterminate).toBe(false);
    expect(screen.getByText("3 selected")).toBeInTheDocument();
    fireEvent.click(all);
    expect(all).not.toBeChecked();
    expect(screen.getByText("Select all")).toBeInTheDocument();
  });

  it("refuses a file over 2 MB without reading it", async () => {
    render();
    fireEvent.click(await screen.findByRole("button", { name: "Import CSV" }));
    const dialog = await screen.findByRole("dialog");
    const file = new File(["email\n"], "big.csv", { type: "text/csv" });
    const read = vi.fn(async () => "email\n");
    Object.defineProperties(file, { size: { value: CSV_MAX_BYTES + 1 }, text: { value: read } });
    fireEvent.change(within(dialog).getByLabelText("CSV file"), { target: { files: [file] } });
    expect(await within(dialog).findByTestId("gtm-import-file-error")).toHaveTextContent("The file is 2.0 MB: at most 2 MB (2,000,000 bytes) in one import.");
    expect(read).not.toHaveBeenCalled();
    expect(within(dialog).getByRole("button", { name: "Import" })).toBeDisabled();
  });

  it("previews each row with its line in the file, and warns of rows with no email or name", async () => {
    render({ "GtmService.ImportContactsCSV": { response: { rows: [], created: 1, failed: 1 } } });
    fireEvent.click(await screen.findByRole("button", { name: "Import CSV" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("CSV"), { target: { value: 'email,name,notes\nzoe@x.example,Zoe Park,"two\nlines"\n,,just notes\n' } });
    expect(within(dialog).getByTestId("gtm-import-warnings")).toHaveTextContent("Line 4 has no email or name: that row will be refused, and the rest imported.");
    const cells = within(dialog).getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("cell")[0]!.textContent);
    expect(cells).toEqual(["2", "4"]);
    // A row refused alone does not hold the rest back.
    expect(within(dialog).getByRole("button", { name: "Import 2 rows" })).toBeEnabled();
    fireEvent.change(within(dialog).getByLabelText("CSV"), { target: { value: 'email\n"a@x.example"b\n' } });
    expect(within(dialog).getByTestId("gtm-import-problems")).toHaveTextContent("Line 2: text after a closing quote.");
  });
});
