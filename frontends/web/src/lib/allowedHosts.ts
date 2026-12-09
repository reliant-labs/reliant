// Copyright (c) 2025 Reliant Labs

/**
 * The hosts a pasted API key may be sent to (CreateApiKeyConnection
 * `allowed_hosts`), checked as they are typed so a mistake is caught before
 * the key is sent. The server stays the authority: it applies the full rules
 * (public suffixes, IDNA validity, local and metadata names) and its refusal
 * is shown in the same place.
 *
 * The grammar is the server's: exact host names, no scheme, path, port or
 * wildcard, no IP address, at most 20. An entry is normalized the way the
 * server does it: trimmed, lower-cased, Unicode names as ASCII, one trailing
 * dot dropped.
 *
 * A refused entry is never quoted back. Someone may paste the key into the
 * wrong field, so an error names the entry by its position ("Host 2: …").
 */

/** The most hosts one connection may list (the server's limit). */
export const MAX_ALLOWED_HOSTS = 20;

/**
 * From this instant an HTTP connection without allowed hosts stops working
 * (owner decision; the server holds the same date). The one place the web
 * app names it.
 */
export const UNPINNED_REFUSED_FROM = "2027-01-20T00:00:00Z";

/** UNPINNED_REFUSED_FROM as people read it: "20 Jan 2027". */
export function unpinnedDeadlineLabel(): string {
  return new Date(UNPINNED_REFUSED_FROM).toLocaleDateString("en-GB", {
    day: "numeric",
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  });
}

export type HostEntryResult =
  | { ok: true; host: string }
  /** `secret` is true when the entry looked like a key: the caller must clear it, not keep it in view. */
  | { ok: false; reason: string; secret: boolean };

const KEY_PREFIX = /^(sk|pk|rk|ghp|gho|ghs|ghu|ghr|github_pat|glpat|xox[abeprs]|AKIA|ASIA|AIza|ya29)[-_.]?[A-Za-z0-9]/;
const LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const IPV4 = /^\d{1,3}(\.\d{1,3}){3}$/;
const PRIVATE_SUFFIXES = [".local", ".internal", ".localhost"];

/**
 * Whether a value looks like a credential rather than a host: a known key
 * prefix, a long run without dots, or a long unbroken token. Errs towards
 * yes: the cost is only that the field is cleared.
 */
export function looksLikeSecret(value: string): boolean {
  const v = value.trim();
  if (KEY_PREFIX.test(v)) return true;
  if (!v.includes(".") && v.length >= 20) return true;
  return /[A-Za-z0-9_+/=-]{40,}/.test(v);
}

/** Lower-case ASCII for a name with Unicode in it, as a browser (and the server) would send it. */
function toASCII(host: string): string | null {
  // eslint-disable-next-line no-control-regex
  if (/^[\x00-\x7f]*$/.test(host)) return host;
  try {
    return new URL(`https://${host}/`).hostname;
  } catch {
    return null;
  }
}

/** One entry, normalized, or why it is refused (never quoting it). */
export function normalizeHostEntry(raw: string): HostEntryResult {
  const value = raw.trim();
  const refuse = (reason: string): HostEntryResult => ({ ok: false, reason, secret: false });
  if (value === "") return refuse("enter a host name.");
  if (looksLikeSecret(value)) {
    return { ok: false, reason: "this looks like a key, not a host name, so it was cleared. Paste the key in the API key field.", secret: true };
  }
  if (/\s/.test(value)) return refuse("a host name can't contain spaces.");
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(value) || value.includes("://")) return refuse("enter just the host name, without https://.");
  if (/[/?#]/.test(value)) return refuse("enter just the host name, without a path.");
  if (value.includes("@")) return refuse("enter just the host name, without a user name.");
  if (value.includes("*")) return refuse("wildcards aren't allowed; list each host exactly.");
  if (value.startsWith("[") || value.split(":").length > 2) return refuse("IP addresses aren't allowed; use the API's host name.");
  if (value.includes(":")) return refuse("leave out the port: the key is only sent over HTTPS, on port 443.");

  const ascii = toASCII(value);
  if (ascii === null) return refuse("this isn't a valid host name.");
  const host = ascii.toLowerCase().replace(/\.$/, "");
  if (IPV4.test(host)) return refuse("IP addresses aren't allowed; use the API's host name.");
  if (host.length > 253) return refuse("a host name is at most 253 characters.");
  const labels = host.split(".");
  if (labels.some((label) => !LABEL.test(label))) return refuse("this isn't a valid host name.");
  if (labels.length < 2) return refuse("enter a full host name, such as api.example.com.");
  if (PRIVATE_SUFFIXES.some((suffix) => host.endsWith(suffix))) return refuse("local and internal names aren't allowed.");
  return { ok: true, host };
}

/** Splits typed or pasted text into entries: commas, spaces and new lines separate hosts. */
export function splitHostEntries(text: string): string[] {
  return text.split(/[\s,;]+/).filter(Boolean);
}
