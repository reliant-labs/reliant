// Copyright (c) 2026 Reliant Labs

/**
 * Create or edit an auto-approve rule (CreateAutoRule / UpdateAutoRule).
 *
 * A rule is a person's: every web user is one, and the server refuses an
 * agent. Its kind is chosen once. An EMAIL_SEND rule sends an email-type
 * item (EMAIL, COLD_OUTREACH) with no approval card when its campaign,
 * format and every recipient are in scope, under its hourly and daily caps,
 * from the one Gmail account it is bound to; "Send drafts without item
 * review" (off by default) also covers an email still in REVIEW. An
 * ITEM_APPROVE rule approves a non-email item that reaches REVIEW. Neither
 * ever covers a fact (claim) or a strategy. An edit names the revision it
 * read; the rule's revision moves, so a send evaluated under the old one is
 * refused.
 */

import type { MessageInitShape } from "@bufbuild/protobuf";
import { useMemo, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { GtmAutoRuleKind, GtmItemFormat, type GtmAutoRule, type GtmAutoRuleSettingsSchema } from "@/gen/reliant/v1/gtm_pb";
import { useConnections } from "@/hooks/connection-queries";
import { useCreateAutoRule, useListCampaigns, useUpdateAutoRule } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { SendAsSelect } from "../shared/SendAsSelect";
import { formatLabel, isEmailFormat, ITEM_FORMATS } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";

const SELECT =
  "h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

export const RULE_KIND_LABEL: Record<number, string> = {
  [GtmAutoRuleKind.EMAIL_SEND]: "Send emails",
  [GtmAutoRuleKind.ITEM_APPROVE]: "Approve items",
};

/** "a.com, b.com" or one per line → ["a.com", "b.com"], lower-cased. */
export const listOf = (text: string) => [...new Set(text.split(/[,\s]+/).map((t) => t.trim().toLowerCase()).filter(Boolean))];

const EMAIL_FORMATS: GtmItemFormat[] = ITEM_FORMATS.filter(isEmailFormat);
const OTHER_FORMATS: GtmItemFormat[] = ITEM_FORMATS.filter((f) => !isEmailFormat(f));

const DOMAIN = /^[a-z0-9-]+(\.[a-z0-9-]+)+$/;
const ADDRESS = /^[^@\s]+@[a-z0-9-]+(\.[a-z0-9-]+)+$/;

export function AutoRuleForm({ rule, onClose }: { rule?: GtmAutoRule; onClose: () => void }) {
  const orgId = useGtmOrgId();
  const [kind, setKind] = useState<GtmAutoRuleKind>(rule?.kind ?? GtmAutoRuleKind.EMAIL_SEND);
  const [name, setName] = useState(rule?.name ?? "");
  const [enabled, setEnabled] = useState(rule?.enabled ?? false);
  // A new rule starts on specific campaigns with none chosen: covering every
  // campaign is a choice the person makes.
  const [allCampaigns, setAllCampaigns] = useState(rule?.allCampaigns ?? false);
  const [campaignIds, setCampaignIds] = useState<string[]>(rule?.campaignIds ?? []);
  const [formats, setFormats] = useState<GtmItemFormat[]>(rule?.formats ?? [GtmItemFormat.EMAIL]);
  const [anyRecipient, setAnyRecipient] = useState(rule?.allowAnyRecipient ?? false);
  const [domains, setDomains] = useState((rule?.allowedDomains ?? []).join(", "));
  const [addresses, setAddresses] = useState((rule?.allowedAddresses ?? []).join("\n"));
  // Optional lower limits of the rule's own; blank is none (the org's caps).
  const [hourlyCap, setHourlyCap] = useState(rule?.hourlyCap ? String(rule.hourlyCap) : "");
  const [dailyCap, setDailyCap] = useState(rule?.dailyCap ? String(rule.dailyCap) : "");
  const [connectionId, setConnectionId] = useState(rule?.connectionId ?? "");
  const [sendFromReview, setSendFromReview] = useState(rule?.sendFromReview ?? false);
  const [fromAddress, setFromAddress] = useState(rule?.fromAddress ?? "");

  const campaignsQ = useListCampaigns({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const campaigns = campaignsQ.data?.campaigns ?? [];
  const gmail = useConnections("gmail");
  const accounts = useMemo(
    () => (gmail.data ?? []).map((c) => ({ id: c.id, address: c.senderId || c.accountLabel, label: c.name || c.accountLabel })),
    [gmail.data],
  );
  // A rule's account stays choosable even when it is no longer among yours.
  const boundAddress = accounts.find((a) => a.id === connectionId)?.address ?? (connectionId === rule?.connectionId ? rule?.senderAddress ?? "" : "");

  const onError = useGtmWriteError();
  const createR = useCreateAutoRule({ onSuccess: onClose, onError });
  const updateR = useUpdateAutoRule({ onSuccess: onClose, onError });
  const busy = createR.isPending || updateR.isPending;

  const email = kind === GtmAutoRuleKind.EMAIL_SEND;
  const kindFormats = email ? EMAIL_FORMATS : OTHER_FORMATS;
  const chosenFormats = formats.filter((f) => kindFormats.includes(f));
  const domainList = listOf(domains);
  const addressList = listOf(addresses);
  const hourly = hourlyCap.trim() ? Number(hourlyCap) : 0;
  const daily = dailyCap.trim() ? Number(dailyCap) : 0;
  const problems = [
    !name.trim() && "a name",
    !allCampaigns && campaignIds.length === 0 && "a campaign (or every campaign)",
    chosenFormats.length === 0 && "a format",
    email && !anyRecipient && domainList.length + addressList.length === 0 && "allowed recipients",
    email && domainList.some((d) => !DOMAIN.test(d)) && "domains like example.com",
    email && addressList.some((a) => !ADDRESS.test(a)) && "addresses like ann@example.com",
    email && (!Number.isInteger(hourly) || hourly < 0 || hourly > 1000) && "an hourly limit from 1 to 1000, or none",
    email && (!Number.isInteger(daily) || daily < 0 || daily > 10000) && "a daily limit from 1 to 10000, or none",
    email && hourly > 0 && daily > 0 && hourly > daily && "an hourly limit at most the daily one",
    email && (!connectionId || !boundAddress) && "the Gmail account it sends from",
  ].filter(Boolean) as string[];

  function save() {
    const settings: MessageInitShape<typeof GtmAutoRuleSettingsSchema> = {
      name: name.trim(),
      enabled,
      allCampaigns,
      campaignIds: allCampaigns ? [] : campaignIds,
      formats: chosenFormats,
      ...(email
        ? {
            allowAnyRecipient: anyRecipient,
            allowedDomains: anyRecipient ? [] : domainList,
            allowedAddresses: anyRecipient ? [] : addressList,
            hourlyCap: hourly,
            dailyCap: daily,
            connectionId,
            senderAddress: boundAddress,
            sendFromReview,
            fromAddress,
          }
        : {}),
    };
    if (!rule) createR.mutate({ orgId, kind, settings });
    else updateR.mutate({ orgId, id: rule.id, expectedRevision: rule.revision, settings });
  }

  const toggle = <T,>(list: T[], v: T, on: boolean) => (on ? [...list.filter((x) => x !== v), v] : list.filter((x) => x !== v));

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      sheetOnMobile
      title={rule ? "Edit rule" : "New auto-approve rule"}
      description={rule?.name}
      footer={
        <div className="flex w-full flex-wrap items-center justify-between gap-3">
          <p className="text-xs text-ink-muted">{problems.length ? `Needs ${problems.join(", ")}.` : ""}</p>
          <div className="flex gap-2">
            <Button variant="secondary" size="sm" onClick={onClose} disabled={busy}>
              Cancel
            </Button>
            <Button variant="primary" size="sm" onClick={save} loading={busy} disabled={problems.length > 0}>
              {rule ? "Save" : "Add rule"}
            </Button>
          </div>
        </div>
      }
    >
      <div className="space-y-4 text-sm" data-testid="gtm-rule-form">
        <div className="grid gap-4 sm:grid-cols-2">
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Name</span>
            <Input value={name} onChange={(e) => setName(e.target.value)} />
          </label>
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">What it does</span>
            <select
              className={SELECT}
              value={kind}
              disabled={!!rule}
              onChange={(e) => setKind(Number(e.target.value) as GtmAutoRuleKind)}
              aria-label="What it does"
            >
              <option value={GtmAutoRuleKind.EMAIL_SEND}>Send emails without an approval card</option>
              <option value={GtmAutoRuleKind.ITEM_APPROVE}>Approve posts and other items in review</option>
            </select>
          </label>
        </div>
        <ToggleSwitch checked={enabled} onChange={setEnabled} label="On" description="A rule that is off does nothing. New rules start off." />

        <fieldset className="space-y-2">
          <legend className="font-medium text-ink">Campaigns</legend>
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={allCampaigns} onChange={(e) => setAllCampaigns(e.target.checked)} />
            Every campaign, and items in none
          </label>
          {!allCampaigns && (
            <div className="grid gap-1.5 sm:grid-cols-2" data-testid="gtm-rule-campaigns">
              {campaigns.map((c) => (
                <label key={c.id} className="flex items-center gap-2">
                  <input type="checkbox" checked={campaignIds.includes(c.id)} onChange={(e) => setCampaignIds(toggle(campaignIds, c.id, e.target.checked))} />
                  {c.name}
                </label>
              ))}
              {campaigns.length === 0 && <p className="text-ink-muted">No campaigns yet.</p>}
            </div>
          )}
        </fieldset>

        <fieldset className="space-y-2">
          <legend className="font-medium text-ink">Formats</legend>
          <div className="flex flex-wrap gap-x-4 gap-y-1.5">
            {kindFormats.map((f) => (
              <label key={f} className="flex items-center gap-2">
                <input type="checkbox" checked={formats.includes(f)} onChange={(e) => setFormats(toggle(formats, f, e.target.checked))} />
                {formatLabel(f)}
              </label>
            ))}
          </div>
        </fieldset>

        {email && (
          <div className="space-y-4 rounded-lg border border-border p-3" data-testid="gtm-rule-email">
            <fieldset className="space-y-2">
              <legend className="font-medium text-ink">Recipients</legend>
              <label className="flex items-center gap-2">
                <input type="checkbox" checked={anyRecipient} onChange={(e) => setAnyRecipient(e.target.checked)} />
                Anyone (every recipient is allowed)
              </label>
              {!anyRecipient && (
                <div className="grid gap-4 sm:grid-cols-2">
                  <label className="block space-y-1.5">
                    <span className="text-ink">Allowed domains</span>
                    <Input value={domains} onChange={(e) => setDomains(e.target.value)} placeholder="example.com" />
                  </label>
                  <label className="block space-y-1.5">
                    <span className="text-ink">Allowed addresses</span>
                    <Textarea value={addresses} onChange={(e) => setAddresses(e.target.value)} rows={2} placeholder="ann@example.com" />
                  </label>
                </div>
              )}
              <p className="text-xs text-ink-muted">Every recipient must be allowed, and none on the suppression list.</p>
            </fieldset>
            <div className="grid gap-4 sm:grid-cols-2">
              <label className="block space-y-1.5">
                <span className="font-medium text-ink">This rule's limit per hour</span>
                <Input type="number" min={1} max={1000} value={hourlyCap} onChange={(e) => setHourlyCap(e.target.value)} placeholder="The org's cap" />
              </label>
              <label className="block space-y-1.5">
                <span className="font-medium text-ink">This rule's limit per day</span>
                <Input type="number" min={1} max={10000} value={dailyCap} onChange={(e) => setDailyCap(e.target.value)} placeholder="The org's cap" />
              </label>
              <p className="text-xs text-ink-muted sm:col-span-2">
                Optional. The org's caps always apply, counted across every rule; a limit here can only be lower.
              </p>
            </div>
            <label className="block space-y-1.5">
              <span className="font-medium text-ink">Sends from</span>
              <select className={SELECT} value={connectionId} onChange={(e) => setConnectionId(e.target.value)} aria-label="Sends from">
                <option value="">Choose a Gmail account</option>
                {rule?.connectionId && !accounts.some((a) => a.id === rule.connectionId) && <option value={rule.connectionId}>{rule.senderAddress}</option>}
                {accounts.map((a) => (
                  <option key={a.id} value={a.id}>
                    {a.address}
                  </option>
                ))}
              </select>
              <span className="block text-xs text-ink-muted">A send that would go out from any other account is not covered and asks for a card.</span>
            </label>
            {connectionId && (
              <SendAsSelect
                connectionId={connectionId}
                value={fromAddress}
                onChange={setFromAddress}
                label="Sends as"
                primaryLabel="Primary address only"
                hint="The rule covers a send only when its channel sends as exactly this address. Any other alias asks for a card."
              />
            )}
            <ToggleSwitch
              checked={sendFromReview}
              onChange={setSendFromReview}
              label="Send drafts without item review"
              description="Off: only emails a person approved are sent. On: an email still in review is sent too, approved by this rule as it goes out."
            />
          </div>
        )}
      </div>
    </Modal>
  );
}
