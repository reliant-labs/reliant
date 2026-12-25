// Copyright (c) 2026 Reliant Labs
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const env = vi.hoisted(() => ({
  org: null as { id: string; slug: string } | null,
  tabOrg: "org-1",
  phone: false,
  inCall: false,
  unsaved: false,
}));

vi.mock("@/components/Voice/voiceCallStore", () => ({
  callActive: () => env.inCall,
  useVoiceCallStore: { getState: () => ({ phase: "idle" }) },
}));
vi.mock("@/store/activeOrgStore", () => ({ getActiveOrgId: () => env.tabOrg }));
vi.mock("../routeOrg", () => ({ currentRouteOrg: () => env.org }));
vi.mock("../unsavedWork", () => ({ hasUnsavedWork: () => env.unsaved, watchEditedFields: vi.fn() }));
vi.mock("../mobileRedirect", () => ({
  // As the real one: GTM stays on its own page on a phone.
  shouldRedirectToMobileNow: ({ pathname }: { pathname: string }) => env.phone && !pathname.startsWith("/gtm"),
  mobilePathFor: (pathname: string, search = "") => (pathname === "/inbox" ? `/m/inbox${search}` : "/m"),
}));

import { answerPushLink, listenForPushLinks } from "../pushLinks";

const at = (pathname: string, search = "") => ({ pathname, search });

beforeEach(() => {
  Object.assign(env, { org: { id: "org-1", slug: "acme" }, tabOrg: "org-1", phone: false, inCall: false, unsaved: false });
});

describe("answerPushLink", () => {
  it("is showing when the page is on screen in the link's org, by id or slug", () => {
    expect(answerPushLink("/o/org-1/inbox", at("/o/acme/inbox"))).toBe("showing");
    expect(answerPushLink("/o/acme/inbox", at("/o/acme/inbox"))).toBe("showing");
    // Work in progress does not matter when nothing has to move.
    env.unsaved = true;
    expect(answerPushLink("/o/org-1/inbox", at("/o/acme/inbox"))).toBe("showing");
  });

  it("is not showing for the same page of another org", () => {
    expect(answerPushLink("/o/org-2/inbox", at("/o/acme/inbox"))).toBe("free");
    env.unsaved = true;
    expect(answerPushLink("/o/org-2/inbox", at("/o/acme/inbox"))).toBe("busy");
  });

  it("goes by the tab's org on a page that names none", () => {
    env.org = null;
    expect(answerPushLink("/o/org-1/inbox", at("/inbox"))).toBe("showing");
    expect(answerPushLink("/o/org-2/inbox", at("/inbox"))).toBe("free");
    expect(answerPushLink("/inbox", at("/inbox"))).toBe("showing");
  });

  it("knows the phone's page, and that a GTM page has none", () => {
    env.phone = true;
    env.org = null;
    expect(answerPushLink("/o/org-1/inbox", at("/m/inbox"))).toBe("showing");
    expect(answerPushLink("/o/org-1/gtm/plan", at("/m"))).toBe("free");
    env.org = { id: "org-1", slug: "acme" };
    expect(answerPushLink("/o/org-1/gtm/plan", at("/o/acme/gtm/plan"))).toBe("showing");
  });

  it("tells pages apart by their query", () => {
    expect(answerPushLink("/o/org-1/inbox?item=1", at("/o/acme/inbox", "?item=1"))).toBe("showing");
    expect(answerPushLink("/o/org-1/inbox?item=1", at("/o/acme/inbox"))).toBe("free");
  });

  it("matches a link with a query, however the window's URL writes it", () => {
    const link = "/o/org-1/inbox?projects=all";
    expect(answerPushLink(link, at("/o/acme/inbox", "?projects=all"))).toBe("showing");
    expect(answerPushLink(link, at("/o/acme/inbox"))).toBe("free");
    expect(answerPushLink(link, at("/o/acme/inbox", "?projects=p1"))).toBe("free");
    expect(answerPushLink("/o/org-1/inbox?projects=a,b&focus=a", at("/o/acme/inbox", "?focus=a&projects=a%2Cb"))).toBe("showing");
    // A link that names no projects leaves the window's as they are.
    env.unsaved = true;
    expect(answerPushLink("/o/org-1/c/1", at("/o/acme/c/1", "?projects=p1&focus=p1"))).toBe("showing");
    expect(answerPushLink("/o/org-1/c/1", at("/o/acme/c/1", "?projects=p1&view=detailed"))).toBe("busy");
    env.unsaved = false;
    env.phone = true;
    env.org = null;
    expect(answerPushLink(link, at("/m/inbox", "?projects=all"))).toBe("showing");
    expect(answerPushLink(link, at("/m/inbox"))).toBe("free");
  });

  it("is busy with unsaved work, in a call and in a sign-in or setup flow", () => {
    env.unsaved = true;
    expect(answerPushLink("/o/org-1/inbox", at("/o/acme/c/1"))).toBe("busy");
    env.unsaved = false;
    env.inCall = true;
    expect(answerPushLink("/o/org-1/inbox", at("/o/acme/c/1"))).toBe("busy");
    env.inCall = false;
    expect(answerPushLink("/o/org-1/inbox", at("/onboarding"))).toBe("busy");
    expect(answerPushLink("/o/org-1/inbox", at("/auth/callback"))).toBe("busy");
    expect(answerPushLink("/o/org-1/inbox", at("/o/acme/c/1"))).toBe("free");
  });
});

describe("listenForPushLinks", () => {
  const container = Object.assign(new EventTarget(), { startMessages: vi.fn() });
  beforeEach(() => void Object.defineProperty(navigator, "serviceWorker", { value: container, configurable: true }));
  afterEach(() => {
    delete (navigator as { serviceWorker?: unknown }).serviceWorker;
    delete (window as { electronAPI?: unknown }).electronAPI;
  });
  const send = (data: unknown, port?: { postMessage: (answer: unknown) => void }) => {
    const event = new MessageEvent("message", { data });
    Object.defineProperty(event, "ports", { value: port ? [port] : [] });
    container.dispatchEvent(event);
  };

  it("answers a question, opens a link unchanged, and ignores anything else", () => {
    const navigate = vi.fn();
    const stop = listenForPushLinks({ navigate });
    const port = { postMessage: vi.fn() };
    send({ type: "reliant:push-ask", path: "/o/org-2/inbox" }, port);
    expect(port.postMessage).toHaveBeenCalledWith("free");
    expect(navigate).not.toHaveBeenCalled();

    send({ type: "reliant:push-open", path: "/o/org-2/inbox?projects=all" });
    expect(navigate).toHaveBeenCalledExactlyOnceWith({ href: "/o/org-2/inbox?projects=all" });

    for (const path of ["//evil.example", "https://evil.example", 1]) send({ type: "reliant:push-open", path });
    for (const data of [null, "text", { type: "other", path: "/x" }]) send(data);
    stop();
    send({ type: "reliant:push-open", path: "/o/org-2/inbox" });
    expect(navigate).toHaveBeenCalledTimes(1);
  });

  it("does nothing in the desktop app", () => {
    (window as { electronAPI?: unknown }).electronAPI = {};
    const navigate = vi.fn();
    listenForPushLinks({ navigate });
    send({ type: "reliant:push-open", path: "/inbox" });
    expect(navigate).not.toHaveBeenCalled();
  });
});
