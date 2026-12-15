// Copyright (c) 2026 Reliant Labs

/**
 * The send-as alias picker (ListGmailSendAs): the addresses a Gmail
 * connection of yours can send as, read live from Gmail. "" is the mailbox's
 * primary address. An alias Gmail has not accepted (pending verification) is
 * listed but cannot be chosen: a send as it would be refused. A value no
 * longer in the list stays choosable, so an edit does not drop it silently.
 *
 * A server with aliases off (aliases_enabled false: GTM_SEND_AS_ALIAS_ENABLED,
 * off until every worker enforces them) refuses a new alias. Then there is
 * no picker; an alias already set can only be kept or cleared.
 */

import { useListGmailSendAs } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "./GtmShell";

const SELECT =
  "h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** Why an alias cannot be sent as, from Gmail's verification status. */
export const sendAsStatus = (status: string) => (status === "pending" ? "pending verification" : status ? `verification ${status}` : "not verified");

export function SendAsSelect({
  connectionId,
  value,
  onChange,
  label,
  primaryLabel,
  hint,
}: {
  /** The Gmail connection to list; "" is your default. */
  connectionId: string;
  value: string;
  onChange: (value: string) => void;
  label: string;
  primaryLabel: string;
  hint: string;
}) {
  const orgId = useGtmOrgId();
  const list = useListGmailSendAs({ orgId, connectionId }, { enabled: !!orgId });
  const aliases = (list.data?.addresses ?? []).filter((a) => !a.isPrimary);
  const primary = list.data?.addresses.find((a) => a.isPrimary)?.email;
  if (list.data && !list.data.aliasesEnabled) {
    if (!value) return null;
    return (
      <label className="block space-y-1.5" data-testid="gtm-send-as">
        <span className="font-medium text-ink">{label}</span>
        <select className={SELECT} value={value} onChange={(e) => onChange(e.target.value)} aria-label={label}>
          <option value="">{primaryLabel}</option>
          <option value={value}>{value}</option>
        </select>
        <span className="block text-xs text-ink-muted">Send-as aliases are not turned on for this server: keep this one, or go back to the mailbox&apos;s own address.</span>
      </label>
    );
  }
  if (!list.data) return null;
  return (
    <label className="block space-y-1.5" data-testid="gtm-send-as">
      <span className="font-medium text-ink">{label}</span>
      <select className={SELECT} value={value} onChange={(e) => onChange(e.target.value)} aria-label={label}>
        <option value="">{primary ? `${primaryLabel} (${primary})` : primaryLabel}</option>
        {value && !aliases.some((a) => a.email === value) && <option value={value}>{value} (not listed by Gmail now)</option>}
        {aliases.map((a) => (
          <option key={a.email} value={a.email} disabled={!a.sendable}>
            {a.sendable ? a.email : `${a.email} (${sendAsStatus(a.verificationStatus)})`}
          </option>
        ))}
      </select>
      <span className="block text-xs text-ink-muted">
        {list.isError ? "Could not read the send-as addresses from Gmail; check the connection on the Connectors page. " : ""}
        {hint}
      </span>
    </label>
  );
}
