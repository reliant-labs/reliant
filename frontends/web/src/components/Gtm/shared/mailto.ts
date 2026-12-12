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
 * 2,000 characters). A link longer than MAILTO_MAX leaves whole parts out,
 * the body first, then the subject, then the recipients, until it fits, and
 * says which, so the person copies each and pastes it in: nothing is ever cut
 * silently.
 */

/** The longest mailto: link we hand a mail client. */
export const MAILTO_MAX = 2000;

export interface MailtoEmail {
  to: string[];
  subject: string;
  /** The body as stored (Markdown, which reads as plain text). */
  body: string;
}

/** A part of an email a mailto: link can leave out for length. */
export type MailtoPart = "body" | "subject" | "recipients";

export interface MailtoTarget {
  /** The mailto: link, never longer than MAILTO_MAX. */
  url: string;
  /** False when the body was left out of url for length: copy it in. */
  withBody: boolean;
  /** Every part left out of url for length, in the order body, subject, recipients. */
  omitted: MailtoPart[];
  /** The body, as the link carries it, for Copy. */
  body: string;
  /** The subject, for Copy. */
  subject: string;
  /** The recipients, comma-separated, for Copy. */
  recipients: string;
}

/** RFC 6068 percent-encoding: encodeURIComponent, keeping "@" readable in an address. */
function encodeAddress(address: string): string {
  return encodeURIComponent(address.trim()).replace(/%40/g, "@");
}

/** A query value: line breaks as CRLF, then percent-encoded. */
function encodeField(value: string): string {
  return encodeURIComponent(value.replace(/\r?\n/g, "\r\n"));
}

/**
 * The mailto: link for an email, as whole as fits under MAILTO_MAX: the body
 * goes first, then the subject, then the recipients (keeping the subject when
 * it fits without them).
 */
export function mailtoTarget(email: MailtoEmail): MailtoTarget {
  const addresses = email.to.map((a) => a.trim()).filter(Boolean);
  const body = email.body.trim();
  const subject = email.subject.trim();
  const to = addresses.map(encodeAddress).join(",");
  const subjectQ = subject ? `subject=${encodeField(subject)}` : "";
  const bodyQ = body ? `body=${encodeField(body)}` : "";
  const link = (path: string, ...query: string[]) => {
    const q = query.filter(Boolean).join("&");
    return `mailto:${path}${q ? `?${q}` : ""}`;
  };
  const candidates: [string, MailtoPart[]][] = [
    [link(to, subjectQ, bodyQ), []],
    [link(to, subjectQ), ["body"]],
    [link(to), ["body", "subject"]],
    [link("", subjectQ), ["body", "recipients"]],
  ];
  const [url, omitted] = candidates.find(([u]) => u.length <= MAILTO_MAX) ?? ["mailto:", ["body", "subject", "recipients"] as MailtoPart[]];
  // An empty part is never "left out": there was nothing to carry.
  const present = omitted.filter((p) => (p === "body" ? body : p === "subject" ? subject : addresses.length));
  return { url, withBody: !present.includes("body"), omitted: present, body, subject, recipients: addresses.join(", ") };
}
