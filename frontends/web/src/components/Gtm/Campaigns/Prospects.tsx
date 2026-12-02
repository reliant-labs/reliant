// Copyright (c) 2026 Reliant Labs

/**
 * A campaign's prospects (ListContacts campaign_id): each contact with their
 * account, segment, status in this campaign, the item that last moved it, and
 * a Suppressed badge when their address or domain is on the suppression list
 * (computed by the server; a suppressed contact is never written to).
 *
 * A person picks contacts and then:
 *   - adds them to another campaign (AddContactsToCampaign; one already in it
 *     is left as it is);
 *   - sets their status here (SetCampaignContactStatus, each on the revision
 *     read). DRAFTED, SENT and REPLIED move by themselves, as items are
 *     drafted, sent and answered, so a person sets only New, Researched,
 *     Meeting and Not a fit;
 *   - asks an agent to research them (a chat with researchProspectsPrompt,
 *     unsent): it records what it finds and marks each Researched or Not a
 *     fit, and drafts nothing.
 *
 * "Add contacts" adds the org's other contacts to this campaign. "Import CSV"
 * is ImportContactsCSV, a person's act: at most 1000 rows, previewed here
 * before anything is sent, then each refused row shown with its line and why.
 * Deleting a contact (DeleteContact, a person's act) can also suppress its
 * address; when an item held by a send in doubt still names the address, the
 * server suppresses it anyway and says which items, to resolve.
 */

import { useQueryClient } from "@tanstack/react-query";
import { ChevronDown, FileUp, Search, Trash2, UserPlus } from "lucide-react";
import { useMemo, useState } from "react";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import DropdownMenu from "@/components/forge-ui/dropdown_menu";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import type { GtmCampaign } from "@/gen/reliant/v1/gtm_pb";
import { GtmProspectOutcome, GtmProspectStatus, type GtmContact, type ImportContactsCSVResponse } from "@/gen/reliant/v1/gtm_prospects_pb";
import {
  useAddContactsToCampaign,
  useDeleteContact,
  useImportContactsCSV,
  useListCampaigns,
  useListContacts,
  useListItems,
  useSetCampaignContactStatus,
} from "@/hooks/gtm-service-hooks_gen";
import { toast } from "@/lib/toast-manager";

import { researchProspectsPrompt } from "../shared/askAgent";
import { useAskAgent } from "../shared/AskAgentButton";
import { useGtmOrgId } from "../shared/GtmShell";
import { ItemDialog } from "../shared/ItemDialog";
import { ProspectStatusBadge, prospectStatusLabel } from "../shared/ui";
import { reportGtmWriteError, useGtmWriteError } from "../shared/writes";

type Row = GtmContact & Record<string, unknown>;

/** The statuses a person sets; DRAFTED, SENT and REPLIED follow the items. */
export const PERSON_STATUSES = [GtmProspectStatus.NEW, GtmProspectStatus.RESEARCHED, GtmProspectStatus.MEETING, GtmProspectStatus.NOT_A_FIT] as const;

/** ImportContactsCSV's limit, and the columns it reads. */
export const CSV_MAX_ROWS = 1000;
export const CSV_COLUMNS = ["email", "name", "title", "company", "domain", "website", "linkedin_url", "segment", "notes"] as const;

export const RESEARCH_CHAT_OPENED = "Chat opened: send the prompt to research the picked prospects";

export function ProspectsPanel({ campaign }: { campaign: GtmCampaign }) {
  const orgId = useGtmOrgId();
  const contactsQ = useListContacts({ orgId, campaignId: campaign.id, pageSize: 200 }, { enabled: !!orgId });
  const itemsQ = useListItems({ orgId, campaignId: campaign.id, pageSize: 200 }, { enabled: !!orgId });
  const campaignsQ = useListCampaigns({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const contacts = useMemo(() => (contactsQ.data?.contacts ?? []) as Row[], [contactsQ.data]);
  const itemTitle = useMemo(() => new Map((itemsQ.data?.items ?? []).map((i) => [i.id, i.title])), [itemsQ.data]);
  const otherCampaigns = (campaignsQ.data?.campaigns ?? []).filter((c) => c.id !== campaign.id);

  const [q, setQ] = useState("");
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [statusTo, setStatusTo] = useState<GtmProspectStatus | null>(null);
  const [adding, setAdding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [deleting, setDeleting] = useState<GtmContact | null>(null);
  const [openItemId, setOpenItemId] = useState<string | null>(null);
  const onError = useGtmWriteError();
  const { ask, starting, dialog } = useAskAgent({ slug: "research", title: "Ask agent to research", startedToast: RESEARCH_CHAT_OPENED, preferWorkspace: false });

  const shown = contacts.filter((c) => {
    const s = q.trim().toLowerCase();
    return !s || [c.name, c.email, c.title, c.accountName, c.segment].some((v) => v.toLowerCase().includes(s));
  });
  const pickedRows = contacts.filter((c) => picked.has(c.id));
  const toggle = (id: string) =>
    setPicked((cur) => {
      const next = new Set(cur);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  const allShownPicked = shown.length > 0 && shown.every((c) => picked.has(c.id));

  const addTo = useAddContactsToCampaign({
    onSuccess: (res, req) => {
      const name = otherCampaigns.find((c) => c.id === req.campaignId)?.name ?? "the campaign";
      toast.success(`${res.added.length} added to ${name}${res.alreadyInCampaign ? `; ${res.alreadyInCampaign} already in it` : ""}`);
    },
    onError,
  });

  const columns: DataTableColumn<Row>[] = [
    {
      key: "pick",
      header: "Pick",
      srHeader: true,
      width: "44px",
      interactive: true,
      render: (_, c) => (
        <input type="checkbox" className="size-4 accent-ink" checked={picked.has(c.id)} onChange={() => toggle(c.id)} aria-label={`Pick ${c.name || c.email}`} />
      ),
    },
    {
      key: "name",
      header: "Contact",
      stackTitle: true,
      render: (_, c) => (
        <span className="flex min-w-0 flex-col gap-0.5">
          <span className="flex flex-wrap items-center gap-1.5">
            <span className="truncate font-medium text-ink">{c.name || c.email}</span>
            {c.suppressed && <Badge label="Suppressed" variant="error" size="sm" />}
          </span>
          <span className="truncate text-xs text-ink-muted">{[c.title, c.email].filter(Boolean).join(" · ")}</span>
        </span>
      ),
    },
    {
      key: "account",
      header: "Account",
      render: (_, c) =>
        c.accountName ? (
          <span className="flex min-w-0 flex-col gap-0.5">
            <span className="truncate text-ink">{c.accountName}</span>
            {c.accountDomain && <span className="truncate text-xs text-ink-muted">{c.accountDomain}</span>}
          </span>
        ) : (
          <span className="text-ink-muted">—</span>
        ),
    },
    { key: "segment", header: "Segment", width: "150px", render: (_, c) => (c.segment ? <span className="font-mono text-xs text-ink">{c.segment}</span> : <span className="text-ink-muted">—</span>) },
    {
      key: "status",
      header: "Status",
      width: "140px",
      render: (_, c) =>
        c.campaign ? (
          <span className="flex flex-col items-start gap-0.5" title={c.campaign.statusReason || undefined}>
            <ProspectStatusBadge status={c.campaign.status} />
            {c.campaign.statusReason && <span className="line-clamp-2 whitespace-normal text-xs text-ink-muted">{c.campaign.statusReason}</span>}
          </span>
        ) : null,
    },
    {
      key: "lastItem",
      header: "Last item",
      interactive: true,
      render: (_, c) => {
        const id = c.campaign?.lastItemId;
        if (!id) return <span className="text-ink-muted">None yet</span>;
        return (
          <button
            type="button"
            onClick={() => setOpenItemId(id)}
            className="max-w-full truncate rounded-sm text-left text-ink underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            aria-haspopup="dialog"
          >
            {itemTitle.get(id) ?? "Open the item"}
          </button>
        );
      },
    },
    {
      key: "actions",
      header: "Actions",
      srHeader: true,
      width: "56px",
      interactive: true,
      render: (_, c) => (
        <Button variant="ghost" size="xs" className="max-sm:h-8 max-sm:min-w-8" icon={<Trash2 />} onClick={() => setDeleting(c)} aria-haspopup="dialog" aria-label={`Delete ${c.name || c.email}`} />
      ),
    },
  ];

  return (
    <div className="space-y-4" data-testid="gtm-campaign-prospects">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="relative w-full max-w-xs">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-ink-muted" aria-hidden="true" />
          <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search prospects" aria-label="Search prospects" className="pl-8" />
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="secondary" size="sm" leftIcon={<UserPlus />} onClick={() => setAdding(true)} aria-haspopup="dialog">
            Add contacts
          </Button>
          <Button variant="secondary" size="sm" leftIcon={<FileUp />} onClick={() => setImporting(true)} aria-haspopup="dialog">
            Import CSV
          </Button>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-surface-sunken px-3 py-2 text-sm" role="toolbar" aria-label="Picked prospects" data-testid="gtm-prospects-bulk">
        <label className="flex items-center gap-2 text-ink-muted">
          <input
            type="checkbox"
            className="size-4 accent-ink"
            checked={allShownPicked}
            onChange={() => setPicked(allShownPicked ? new Set() : new Set(shown.map((c) => c.id)))}
            disabled={shown.length === 0}
          />
          {picked.size ? `${picked.size} picked` : "Pick all"}
        </label>
        <div className="ml-auto flex flex-wrap gap-2">
          <DropdownMenu
            align="right"
            label="Set status"
            trigger={(props) => (
              <Button {...props} variant="secondary" size="sm" rightIcon={<ChevronDown />} disabled={picked.size === 0}>
                Set status
              </Button>
            )}
            groups={[{ label: "A person sets", items: PERSON_STATUSES.map((s) => ({ label: prospectStatusLabel(s), onClick: () => setStatusTo(s), testId: `gtm-prospect-status-${GtmProspectStatus[s]}` })) }]}
          />
          <DropdownMenu
            align="right"
            label="Add to campaign"
            trigger={(props) => (
              <Button {...props} variant="secondary" size="sm" rightIcon={<ChevronDown />} disabled={picked.size === 0 || otherCampaigns.length === 0} loading={addTo.isPending}>
                Add to campaign
              </Button>
            )}
            groups={[{ items: otherCampaigns.map((c) => ({ label: c.name, onClick: () => addTo.mutate({ orgId, campaignId: c.id, contactIds: [...picked] }) })) }]}
          />
          <Button
            variant="primary"
            size="sm"
            loading={starting}
            disabled={picked.size === 0}
            onClick={() =>
              void ask(
                researchProspectsPrompt({
                  campaignId: campaign.id,
                  campaignName: campaign.name,
                  contacts: pickedRows.map((c) => ({ id: c.id, name: c.name || c.email, company: c.accountName })),
                }),
              )
            }
          >
            Ask agent to research
          </Button>
        </div>
      </div>

      <DataTable
        columns={columns}
        data={shown}
        loading={contactsQ.isPending}
        getRowKey={(c) => c.id}
        stacked
        ariaLabel="Prospects"
        emptyMessage={q ? "No prospect matches." : "No prospects in this campaign yet. Add contacts, import a CSV, or ask an agent to find some."}
      />
      {contactsQ.data?.nextPageToken && <p className="text-sm text-ink-muted">Showing the first 200 prospects.</p>}

      {statusTo !== null && <StatusDialog campaignId={campaign.id} status={statusTo} contacts={pickedRows} onClose={() => setStatusTo(null)} onDone={() => setPicked(new Set())} />}
      {adding && <AddContactsDialog campaign={campaign} inCampaign={new Set(contacts.map((c) => c.id))} onClose={() => setAdding(false)} />}
      {importing && <ImportDialog campaign={campaign} onClose={() => setImporting(false)} />}
      {deleting && (
        <DeleteContactDialog
          contact={deleting}
          onClose={() => setDeleting(null)}
          onDeleted={(id) =>
            setPicked((cur) => {
              const next = new Set(cur);
              next.delete(id);
              return next;
            })
          }
        />
      )}
      <ItemDialog itemId={openItemId} onClose={() => setOpenItemId(null)} />
      {dialog}
    </div>
  );
}

/** Sets the picked contacts' status, each on the revision read; a refused one is said, and the rest still move. */
function StatusDialog({ campaignId, status, contacts, onClose, onDone }: { campaignId: string; status: GtmProspectStatus; contacts: GtmContact[]; onClose: () => void; onDone: () => void }) {
  const orgId = useGtmOrgId();
  const client = useQueryClient();
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const set = useSetCampaignContactStatus();
  const movable = contacts.filter((c) => c.campaign && c.campaign.status !== status);
  const run = async () => {
    setBusy(true);
    let moved = 0;
    let firstError: unknown = null;
    for (const c of movable) {
      try {
        await set.mutateAsync({ orgId, campaignId, contactId: c.id, expectedRevision: c.campaign!.revision, status, reason: reason.trim() });
        moved++;
      } catch (e) {
        firstError ??= e;
      }
    }
    setBusy(false);
    if (firstError) reportGtmWriteError(client, firstError);
    if (moved) toast.success(`${moved} set to ${prospectStatusLabel(status)}`);
    onDone();
    onClose();
  };
  return (
    <Modal
      open
      onClose={onClose}
      size="sm"
      sheetOnMobile
      title={`Set ${contacts.length === 1 ? "1 prospect" : `${contacts.length} prospects`} to ${prospectStatusLabel(status)}?`}
      footer={
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button variant="primary" size="sm" loading={busy} disabled={movable.length === 0} onClick={() => void run()}>
            Set status
          </Button>
        </div>
      }
    >
      <div className="space-y-3 text-sm">
        {movable.length < contacts.length && <p className="text-ink-muted">{contacts.length - movable.length} already at {prospectStatusLabel(status)}: left as they are.</p>}
        <label className="block space-y-1">
          <span className="text-ink-muted">{status === GtmProspectStatus.NOT_A_FIT ? "Why not a fit (optional)" : "Note (optional)"}</span>
          <Textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} maxLength={2000} aria-label="Reason" />
        </label>
      </div>
    </Modal>
  );
}

/** Adds the org's contacts that are not in this campaign yet, NEW. */
function AddContactsDialog({ campaign, inCampaign, onClose }: { campaign: GtmCampaign; inCampaign: Set<string>; onClose: () => void }) {
  const orgId = useGtmOrgId();
  const q = useListContacts({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  const onError = useGtmWriteError();
  const add = useAddContactsToCampaign({
    onSuccess: (res) => {
      toast.success(`${res.added.length} added to ${campaign.name}`);
      onClose();
    },
    onError,
  });
  const others = (q.data?.contacts ?? []).filter((c) => !inCampaign.has(c.id));
  return (
    <Modal
      open
      onClose={onClose}
      size="md"
      sheetOnMobile
      title="Add contacts to this campaign"
      description="They start as New."
      footer={
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose} disabled={add.isPending}>
            Cancel
          </Button>
          <Button variant="primary" size="sm" loading={add.isPending} disabled={chosen.size === 0} onClick={() => add.mutate({ orgId, campaignId: campaign.id, contactIds: [...chosen] })}>
            {chosen.size ? `Add ${chosen.size}` : "Add"}
          </Button>
        </div>
      }
    >
      {q.isPending ? (
        <p className="text-sm text-ink-muted">Loading…</p>
      ) : others.length === 0 ? (
        <p className="text-sm text-ink-muted">Every contact is in this campaign already. Import a CSV to add more.</p>
      ) : (
        <ul className="max-h-80 divide-y divide-border overflow-auto rounded-lg border border-border" aria-label="Contacts not in this campaign">
          {others.map((c) => (
            <li key={c.id}>
              <label className="flex items-center gap-3 px-3 py-2 text-sm">
                <input
                  type="checkbox"
                  className="size-4 accent-ink"
                  checked={chosen.has(c.id)}
                  onChange={() =>
                    setChosen((cur) => {
                      const next = new Set(cur);
                      if (next.has(c.id)) next.delete(c.id);
                      else next.add(c.id);
                      return next;
                    })
                  }
                />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-ink">{c.name || c.email}</span>
                  <span className="block truncate text-xs text-ink-muted">{[c.accountName, c.email].filter(Boolean).join(" · ")}</span>
                </span>
                {c.suppressed && <Badge label="Suppressed" variant="error" size="sm" />}
              </label>
            </li>
          ))}
        </ul>
      )}
    </Modal>
  );
}

/** A CSV as rows of fields (RFC 4180: quoted fields, "" for a quote); a stray quote is an error. */
export function parseCsv(text: string): { rows: string[][]; error?: string } {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  let i = 0;
  const src = text.replace(/^\uFEFF/, "");
  while (i < src.length) {
    const ch = src[i]!;
    if (quoted) {
      if (ch === '"' && src[i + 1] === '"') {
        field += '"';
        i += 2;
        continue;
      }
      if (ch === '"') {
        quoted = false;
        i++;
        continue;
      }
      field += ch;
      i++;
      continue;
    }
    if (ch === '"') {
      if (field !== "") return { rows, error: `line ${rows.length + 1}: a quote inside an unquoted field` };
      quoted = true;
    } else if (ch === ",") {
      row.push(field);
      field = "";
    } else if (ch === "\n" || ch === "\r") {
      if (ch === "\r" && src[i + 1] === "\n") i++;
      row.push(field);
      rows.push(row);
      row = [];
      field = "";
    } else field += ch;
    i++;
  }
  if (quoted) return { rows, error: "a quoted field is never closed" };
  if (field !== "" || row.length > 0) {
    row.push(field);
    rows.push(row);
  }
  return { rows: rows.filter((r) => !(r.length === 1 && r[0]!.trim() === "")) };
}

export interface CsvPreview {
  header: string[];
  rows: string[][];
  /** Why the file would be refused whole; empty when it can go. */
  problems: string[];
}

/** What ImportContactsCSV would make of the file, checked here first: its columns, its row count and each row's width. */
export function previewCsv(text: string): CsvPreview {
  const { rows, error } = parseCsv(text);
  const [rawHeader = [], ...data] = rows;
  const header = rawHeader.map((h) => h.trim().toLowerCase());
  const problems: string[] = [];
  if (error) problems.push(error);
  if (header.length === 0) problems.push("No header row: the first line names the columns.");
  const known = new Set<string>(CSV_COLUMNS);
  const unknown = header.filter((h) => !known.has(h));
  if (unknown.length) problems.push(`Unknown column${unknown.length > 1 ? "s" : ""}: ${unknown.join(", ")}. Use ${CSV_COLUMNS.join(", ")}.`);
  const repeated = header.filter((h, i) => header.indexOf(h) !== i);
  if (repeated.length) problems.push(`Repeated column: ${[...new Set(repeated)].join(", ")}.`);
  if (header.length && !header.includes("email") && !header.includes("name")) problems.push("Needs an email or a name column.");
  const ragged = data.findIndex((r) => r.length !== header.length);
  if (header.length && ragged >= 0) problems.push(`Line ${ragged + 2} has ${data[ragged]!.length} fields, not ${header.length}.`);
  if (data.length === 0 && header.length) problems.push("No data rows.");
  if (data.length > CSV_MAX_ROWS) problems.push(`${data.length} rows: at most ${CSV_MAX_ROWS} in one import.`);
  return { header, rows: data, problems };
}

function ImportDialog({ campaign, onClose }: { campaign: GtmCampaign; onClose: () => void }) {
  const orgId = useGtmOrgId();
  const [text, setText] = useState("");
  const [segment, setSegment] = useState("");
  const [result, setResult] = useState<ImportContactsCSVResponse | null>(null);
  const onError = useGtmWriteError();
  const run = useImportContactsCSV({ onSuccess: setResult, onError });
  const preview = useMemo(() => (text.trim() ? previewCsv(text) : null), [text]);
  const segmentOk = /^([a-z0-9][a-z0-9-]{0,63})?$/.test(segment);
  const canImport = !!preview && preview.problems.length === 0 && segmentOk;
  const failed = result?.rows.filter((r) => r.outcome === GtmProspectOutcome.FAILED) ?? [];
  const suppressed = result?.rows.filter((r) => r.suppressed).length ?? 0;

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      sheetOnMobile
      title="Import contacts from a CSV"
      description={`Up to ${CSV_MAX_ROWS} rows. Each is matched by email, then by company and name; saved contacts are added to ${campaign.name}.`}
      footer={
        <div className="flex w-full justify-end gap-2">
          {result ? (
            <Button variant="primary" size="sm" onClick={onClose}>
              Done
            </Button>
          ) : (
            <>
              <Button variant="secondary" size="sm" onClick={onClose} disabled={run.isPending}>
                Cancel
              </Button>
              <Button
                variant="primary"
                size="sm"
                loading={run.isPending}
                disabled={!canImport}
                onClick={() => run.mutate({ orgId, csv: text, campaignId: campaign.id, segment })}
              >
                {preview && preview.rows.length ? `Import ${preview.rows.length} ${preview.rows.length === 1 ? "row" : "rows"}` : "Import"}
              </Button>
            </>
          )}
        </div>
      }
    >
      {result ? (
        <div className="space-y-3 text-sm" data-testid="gtm-import-result">
          <p className="text-ink">
            {result.created} created, {result.updated} updated, {result.unchanged} unchanged, {result.failed} refused.
            {suppressed ? ` ${suppressed} ${suppressed === 1 ? "is" : "are"} on the suppression list and will not be written to.` : ""}
          </p>
          {failed.length > 0 && (
            <div className="space-y-1">
              <h3 className="font-medium text-ink">Refused rows</h3>
              <ul className="max-h-60 divide-y divide-border overflow-auto rounded-lg border border-border" aria-label="Refused rows" data-testid="gtm-import-failed">
                {failed.map((r) => (
                  <li key={r.line} className="flex gap-3 px-3 py-1.5">
                    <span className="w-16 shrink-0 tabular-nums text-ink-muted">Line {r.line}</span>
                    <span className="text-ink">{r.error}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      ) : (
        <div className="space-y-3 text-sm">
          <p className="text-ink-muted">
            Columns: <span className="font-mono text-xs">{CSV_COLUMNS.join(", ")}</span>. Each row needs an email or a name.
          </p>
          <div className="flex flex-wrap items-center gap-3">
            <label className="inline-flex cursor-pointer items-center gap-2 rounded-md border border-border-strong px-3 py-1.5 text-ink hover:bg-surface-muted">
              <FileUp className="size-4" aria-hidden="true" />
              Choose a file
              <input
                type="file"
                accept=".csv,text/csv"
                className="sr-only"
                aria-label="CSV file"
                onChange={(e) => {
                  const file = e.target.files?.[0];
                  if (file) void file.text().then(setText);
                }}
              />
            </label>
            <span className="text-ink-muted">or paste it below.</span>
          </div>
          <Textarea value={text} onChange={(e) => setText(e.target.value)} rows={6} aria-label="CSV" placeholder={"email,name,company,domain\nana@example.com,Ana Reyes,Example Café,example.com"} className="font-mono text-xs" />
          <label className="block max-w-xs space-y-1">
            <span className="text-ink-muted">Segment for rows with none (optional)</span>
            <Input value={segment} onChange={(e) => setSegment(e.target.value)} placeholder="independent-cafes" aria-label="Default segment" />
          </label>
          {!segmentOk && <p className="text-danger-ink">A segment is a slug: lower-case letters, digits and dashes.</p>}
          {preview && (
            <div className="space-y-2" data-testid="gtm-import-preview">
              {preview.problems.length > 0 ? (
                <ul className="list-disc space-y-0.5 rounded-lg border border-warning-border bg-warning-surface py-2 pl-7 pr-3 text-warning-ink" role="status" data-testid="gtm-import-problems">
                  {preview.problems.map((p) => (
                    <li key={p}>{p}</li>
                  ))}
                </ul>
              ) : (
                <p className="text-ink-muted">
                  {preview.rows.length} {preview.rows.length === 1 ? "row" : "rows"} to import{preview.rows.length > 5 ? "; the first 5:" : ":"}
                </p>
              )}
              {preview.header.length > 0 && preview.rows.length > 0 && (
                <div className="overflow-x-auto rounded-lg border border-border">
                  <table className="w-full text-left text-xs">
                    <thead className="bg-surface-sunken text-ink-muted">
                      <tr>
                        {preview.header.map((h, i) => (
                          <th key={`${h}-${i}`} scope="col" className="px-2 py-1.5 font-medium">
                            {h}
                          </th>
                        ))}
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-border">
                      {preview.rows.slice(0, 5).map((r, ri) => (
                        <tr key={ri}>
                          {preview.header.map((_, ci) => (
                            <td key={ci} className="max-w-48 truncate px-2 py-1.5 text-ink">
                              {r[ci] ?? ""}
                            </td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </Modal>
  );
}

/** Deletes a contact: its campaign rows go, its unsent items lose its address, and it can be suppressed. */
function DeleteContactDialog({ contact, onClose, onDeleted }: { contact: GtmContact; onClose: () => void; onDeleted: (id: string) => void }) {
  const orgId = useGtmOrgId();
  const [suppress, setSuppress] = useState(false);
  const [held, setHeld] = useState<{ ids: string[]; entry: string } | null>(null);
  const onError = useGtmWriteError();
  const del = useDeleteContact({
    onSuccess: (res) => {
      onDeleted(contact.id);
      if (res.heldItemIds.length > 0) {
        setHeld({ ids: res.heldItemIds, entry: res.suppressedEntry });
        return;
      }
      toast.success(res.suppressedEntry ? `Deleted, and ${res.suppressedEntry} suppressed` : "Contact deleted");
      onClose();
    },
    onError,
  });
  const name = contact.name || contact.email;
  return (
    <Modal
      open
      onClose={onClose}
      size="sm"
      sheetOnMobile
      title={held ? "Contact deleted" : `Delete ${name}?`}
      footer={
        <div className="flex w-full justify-end gap-2">
          {held ? (
            <Button variant="primary" size="sm" onClick={onClose}>
              Done
            </Button>
          ) : (
            <>
              <Button variant="secondary" size="sm" onClick={onClose} disabled={del.isPending}>
                Cancel
              </Button>
              <Button variant="danger" size="sm" loading={del.isPending} onClick={() => del.mutate({ orgId, id: contact.id, suppress })}>
                Delete
              </Button>
            </>
          )}
        </div>
      }
    >
      {held ? (
        <p className="rounded-lg border border-warning-border bg-warning-surface px-3 py-2 text-sm text-warning-ink" role="status" data-testid="gtm-delete-held">
          {held.ids.length === 1 ? "An item" : `${held.ids.length} items`} held by a send in doubt still {held.ids.length === 1 ? "names" : "name"} this address, so it was suppressed
          {held.entry ? ` (${held.entry})` : ""}: none of them can send to it. Resolve each send, then edit or pause the item.
        </p>
      ) : (
        <div className="space-y-3 text-sm">
          <p className="text-ink-muted">It leaves every campaign, and its address leaves the recipients of any item not sent yet. Sent items keep their record.</p>
          {contact.email && (
            <label className="flex items-start gap-2 text-ink">
              <input type="checkbox" className="mt-0.5 size-4 accent-ink" checked={suppress} onChange={(e) => setSuppress(e.target.checked)} />
              <span>
                Also suppress <span className="font-mono text-xs">{contact.email}</span>, so nothing is ever sent to it again.
              </span>
            </label>
          )}
        </div>
      )}
    </Modal>
  );
}
