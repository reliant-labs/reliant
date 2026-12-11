// Copyright (c) 2026 Reliant Labs

/**
 * "Open in mail app": an approved email opens in the person's own mail
 * client with its recipients, subject and body filled in (a mailto: link);
 * they send it there and mark it sent (MarkItemEmailSent). Nothing is sent
 * from Reliant. It is the way out for someone with no Gmail connection
 * (research/gtm/phase4/design-repo-free-gtm.md §2.8, G8).
 *
 * The link follows RFC 6068 (https://www.rfc-editor.org/rfc/rfc6068): the
 * recipients are the path, comma-separated; subject and body are query
 * fields, percent-encoded as UTF-8, with every line break as CRLF (%0D%0A).
 *
 * Length: RFC 6068 sets no limit, but clients and operating systems do
 * (Outlook on Windows and some browsers drop or refuse a link past about
 * 2,000 characters). A link longer than MAILTO_MAX leaves the body out and
 * says so, so the person copies the body and pastes it in: the body is never
 * cut silently.
 */

/** The longest mailto: link we hand a mail client. */
export const MAILTO_MAX = 2000;

export interface MailtoEmail {
  to: string[];
  subject: string;
  /** The body as stored (Markdown, which reads as plain text). */
  body: string;
}

export interface MailtoTarget {
  /** The mailto: link. */
  url: string;
  /** False when the body was left out of url for length: copy it in. */
  withBody: boolean;
  /** The body, as the link carries it, for Copy. */
  body: string;
}

/** RFC 6068 percent-encoding: encodeURIComponent, keeping "@" readable in an address. */
function encodeAddress(address: string): string {
  return encodeURIComponent(address.trim()).replace(/%40/g, "@");
}

/** A query value: line breaks as CRLF, then percent-encoded. */
function encodeField(value: string): string {
  return encodeURIComponent(value.replace(/\r?\n/g, "\r\n"));
}

/** The mailto: link for an email, with its body when the link stays under MAILTO_MAX. */
export function mailtoTarget(email: MailtoEmail): MailtoTarget {
  const to = email.to.map((a) => a.trim()).filter(Boolean).map(encodeAddress).join(",");
  const body = email.body.trim();
  const head = `mailto:${to}?subject=${encodeField(email.subject.trim())}`;
  const full = body ? `${head}&body=${encodeField(body)}` : head;
  if (full.length <= MAILTO_MAX) return { url: full, withBody: true, body };
  return { url: head, withBody: false, body };
}
