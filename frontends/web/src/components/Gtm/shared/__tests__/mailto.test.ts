// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import { MAILTO_MAX, mailtoTarget } from "../mailto";

describe("mailtoTarget", () => {
  it("carries the recipients, subject and body, RFC 6068-encoded", () => {
    const t = mailtoTarget({ to: ["ada@example.com", " bob+gtm@example.org "], subject: "Hi & welcome?", body: "Line one\nLine two: 100%" });
    expect(t.withBody).toBe(true);
    expect(t.url).toBe(
      "mailto:ada@example.com,bob%2Bgtm@example.org?subject=Hi%20%26%20welcome%3F&body=Line%20one%0D%0ALine%20two%3A%20100%25",
    );
    // What a mail client decodes is exactly the email.
    const u = new URL(t.url);
    expect(decodeURIComponent(u.pathname)).toBe("ada@example.com,bob+gtm@example.org");
    expect(u.searchParams.get("subject")).toBe("Hi & welcome?");
    expect(u.searchParams.get("body")).toBe("Line one\r\nLine two: 100%");
  });

  it("encodes non-ASCII text as UTF-8", () => {
    const t = mailtoTarget({ to: ["zoë@example.com"], subject: "Café", body: "Grüße 👋" });
    const u = new URL(t.url);
    expect(u.searchParams.get("subject")).toBe("Café");
    expect(u.searchParams.get("body")).toBe("Grüße 👋");
    expect(t.url).not.toMatch(/[^\x21-\x7e]/);
  });

  it("leaves a body too long for a mail link out, never cutting it", () => {
    const body = "word ".repeat(600).trim();
    const t = mailtoTarget({ to: ["ada@example.com"], subject: "Long", body });
    expect(t.withBody).toBe(false);
    expect(t.url).toBe("mailto:ada@example.com?subject=Long");
    expect(t.url.length).toBeLessThanOrEqual(MAILTO_MAX);
    expect(t.body).toBe(body);
  });

  it("omits an empty body", () => {
    expect(mailtoTarget({ to: ["ada@example.com"], subject: "S", body: "  " }).url).toBe("mailto:ada@example.com?subject=S");
  });
});
