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
 * wrong field, so an error names the entry by its position ("Host 2: …"),
 * and a refused entry that may be a key is cleared from the field rather than
 * left in view. Two shapes are keys even when they parse as a host: a key
 * prefix that no host can start with (`ghp_`, `sk_`, `AKIA` as typed) and a
 * JWT (`eyJ….eyJ…`). Otherwise only a refused entry is judged a possible key,
 * so a host such as sky.com, sk-telecom.example.com or a long load-balancer
 * name is accepted.
 *
 * Accepted gap: a dotted value that looks like a key and is also a valid host
 * (`sk-abc.def`) becomes a chip. Real hyphenated keys (`sk-…`, `glpat-…`,
 * `xoxb-…`) have no dot, so the host rules clear them; refusing every host
 * whose first label starts `sk-` would leave no way to list it.
 */

/** The most hosts one connection may list (the server's limit). */
export const MAX_ALLOWED_HOSTS = 20;

/**
 * The instant (RFC 3339) from which an HTTP connection without allowed hosts
 * stops working, or null while it is not scheduled. The server refuses
 * unpinned keys only once its own date is set; set this to the same instant
 * in the same release. The one place the web app names it.
 */
export const UNPINNED_REFUSED_FROM: string | null = null;

/** A refusal instant as people read it: "20 Jan 2027". */
export function unpinnedDeadlineLabel(refusedFrom: string): string {
  return new Date(refusedFrom).toLocaleDateString("en-GB", {
    day: "numeric",
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  });
}

/** The warning on an unpinned connection: dated once the refusal is scheduled. */
export function unpinnedNotice(refusedFrom: string | null): string {
  return refusedFrom
    ? `Unpinned — add allowed hosts by ${unpinnedDeadlineLabel(refusedFrom)}, when keys without them stop working.`
    : "Unpinned — keys without allowed hosts will stop working in a future release.";
}

export type HostEntryResult =
  | { ok: true; host: string }
  /** `secret` is true when the entry may be a key: the caller must clear it, not keep it in view. */
  | { ok: false; reason: string; secret: boolean };

/**
 * Well-known credential prefixes, each with the separator its format uses and
 * in its real case: `sk-`/`pk_`, GitHub `ghp_`, GitLab `glpat-`, Slack
 * `xoxb-`, AWS `AKIA`, Google `AIza` and `ya29.`. A bare `sk` or `gh` is not
 * enough: sky.com and ghost.io are hosts.
 */
const KEY_PREFIX = /^(?:(?:sk|pk|rk)[-_]|gh[pousr]_|github_pat_|glpat-|xox[abeprs]-|AKIA|ASIA|AIza|ya29\.)/;
const LONG_TOKEN = /[A-Za-z0-9_+/=-]{40,}/;
/**
 * The prefixes that are a key even on a value that parses as a host: only
 * forms no host name can start with as typed (an underscore, or upper case).
 * Hyphen forms (`sk-`, `pk-`, `rk-`, `glpat-`, `xoxb-`) can begin a host label
 * and are left to the host rules; so is `ya29.`, a whole label of
 * ya29.example.com, whose real tokens carry `-` or `_` and fail those rules.
 */
const PREFIXED_KEY = /^(?:(?:sk|pk|rk)_|gh[pousr]_|github_pat_|AKIA|ASIA|AIza)/;
/** A JWT: a base64url JSON header and payload, each starting `{"` (`eyJ`). */
const JWT = /^eyJ[\w-]*\.eyJ/;
const LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const IPV4 = /^\d{1,3}(\.\d{1,3}){3}$/;
const PRIVATE_SUFFIXES = [".local", ".internal", ".localhost"];

const KEY_REASON = "this looks like a key, not a host name, so it was cleared. Paste the key in the API key field.";

/**
 * Whether a value that is NOT a valid host looks like a credential: a known
 * key prefix or a long unbroken token. Never asked of a valid host (a 40+
 * character load-balancer label is a host).
 */
export function looksLikeSecret(value: string): boolean {
  const v = value.trim();
  return KEY_PREFIX.test(v) || LONG_TOKEN.test(v);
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

/** The host rules alone: the normalized host, or why it is refused (never quoting it). */
function checkHost(value: string): { ok: true; host: string } | { ok: false; reason: string } {
  const refuse = (reason: string) => ({ ok: false as const, reason });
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

/**
 * One entry, normalized, or why it is refused. A refused entry is cleared
 * (`secret`) when it may be a key: it has a key's prefix or a long token, or
 * it has no dot at all, which a host always has and a short key never does.
 */
export function normalizeHostEntry(raw: string): HostEntryResult {
  const value = raw.trim();
  if (value === "") return { ok: false, reason: "enter a host name.", secret: false };
  // Judged on the value as typed, before any lower-casing: these shapes are
  // keys even when they would parse as a host.
  if (PREFIXED_KEY.test(value) || JWT.test(value)) return { ok: false, reason: KEY_REASON, secret: true };
  const checked = checkHost(value);
  if (checked.ok) return checked;
  if (looksLikeSecret(value)) return { ok: false, reason: KEY_REASON, secret: true };
  if (!value.includes(".")) return { ok: false, reason: `${checked.reason} It was cleared from the field.`, secret: true };
  return { ok: false, reason: checked.reason, secret: false };
}

/** Splits typed or pasted text into entries: commas, spaces and new lines separate hosts. */
export function splitHostEntries(text: string): string[] {
  return text.split(/[\s,;]+/).filter(Boolean);
}
