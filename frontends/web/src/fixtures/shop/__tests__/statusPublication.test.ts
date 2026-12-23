// Copyright (c) 2026 Reliant Labs

/**
 * The shop pack's status page publication, on the wire as fixture mode
 * serves it (the app pack through the read-only fixture transport): prod's
 * page is public and live at its custom domain (bound to @status) and its
 * platform address, PreviewStatusPage answers a whole page with forge's own
 * stylesheet and policy, and the overlays turn it private, give it a failed
 * last update, or refuse a publish on the free page limit with the billing
 * link (overlays/statusPage.ts).
 */

import { createHash } from "node:crypto";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { ConnectError, createClient } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { StatusPageVisibility, StatusService } from "@/gen/controlplane/services/status/v1/status_pb";
import { errorReason } from "@/lib/errorReasons";

import { createFixtureTransport, defineFixturePack } from "../../transport";
import { shopAppPack } from "../app";
import { DEMO_DOMAINS } from "../handlers/console";
import { SHOP_READ_ONLY_MESSAGE } from "../index";
import { STATUS_PAGE_DOMAIN, STATUS_PAGE_ENV } from "../model/status";
import { SHOP_OVERLAYS } from "../overlays";
import { STATUS_PAGE_BILLING_URL } from "../overlays/statusPage";
import { demoNow, MINUTE, resetDemoNowForTests } from "../shopStory";

const NOW = Date.UTC(2026, 10, 10, 15, 0, 0);

function status(...overlays: string[]) {
  const pack = defineFixturePack({ name: "test", extends: [shopAppPack({ now: NOW }), ...overlays.map((name) => SHOP_OVERLAYS[name]())] });
  return createClient(StatusService, createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE }));
}

beforeEach(() => resetDemoNowForTests(NOW));
afterEach(() => resetDemoNowForTests());

describe("the shop pack's status page publication", () => {
  it("prod is public and live at its custom domain and its platform address, published by maya", async () => {
    const { publication } = await status().getStatusPage({ environmentId: STATUS_PAGE_ENV });
    expect(publication?.visibility).toBe(StatusPageVisibility.PUBLIC);
    expect(publication?.customHostnames).toEqual([STATUS_PAGE_DOMAIN]);
    expect(publication?.url).toMatch(/^https:\/\/.+\.sites\.reliantlabs\.dev\/$/);
    expect(publication?.lastWrittenAt && NOW - timestampMs(publication.lastWrittenAt)).toBe(2 * MINUTE);
    expect(publication?.publishedBy).toBe("user-maya");
    expect(publication?.lastError).toBe("");
    expect(publication?.publishingAvailable).toBe(true);
    // The domain serving it is prod's @status binding on the Domains page.
    expect(DEMO_DOMAINS.find((domain) => domain.hostname === STATUS_PAGE_DOMAIN)).toMatchObject({ env: STATUS_PAGE_ENV, target: "@status" });
  });

  it("previews a whole page whose own policy names its stylesheet's hash, as forge writes it", async () => {
    const { indexHtml } = await status().previewStatusPage({ environmentId: STATUS_PAGE_ENV });
    expect(indexHtml.startsWith("<!doctype html>")).toBe(true);
    expect(indexHtml).toContain("<title>Shop status</title>");
    expect(indexHtml).toContain("Some checkouts are failing");
    expect(indexHtml).not.toMatch(/<script/i);
    const style = indexHtml.match(/<style>([\s\S]*?)<\/style>/)?.[1] ?? "";
    const hash = createHash("sha256").update(style).digest("base64");
    expect(indexHtml).toContain(`sha256-${hash.replace("+", "&#43;")}`);
  });

  it("lists the ledger: maya's publish and the publisher's writes, newest first", async () => {
    const { revisions } = await status().listStatusRevisions({ environmentId: STATUS_PAGE_ENV });
    expect(revisions.length).toBeGreaterThan(1);
    expect(revisions.at(-1)).toMatchObject({ actorKind: "person", actorId: "user-maya" });
    expect(revisions.every((r, i) => i === 0 || timestampMs(revisions[i - 1].createdAt!) >= timestampMs(r.createdAt!))).toBe(true);
  });

  it("status-page-private: never published, publishing on", async () => {
    const { publication } = await status("status-page-private").getStatusPage({ environmentId: STATUS_PAGE_ENV });
    expect(publication).toMatchObject({ visibility: StatusPageVisibility.PRIVATE, revision: 0n, publishingAvailable: true, url: "" });
    expect(publication?.lastWrittenAt).toBeUndefined();
  });

  it("status-page-failed-update: public, the last pass failed, the page 8 minutes old", async () => {
    const { publication } = await status("status-page-failed-update").getStatusPage({ environmentId: STATUS_PAGE_ENV });
    expect(publication?.visibility).toBe(StatusPageVisibility.PUBLIC);
    expect(publication?.lastError).not.toBe("");
    expect(publication?.lastError).not.toMatch(/\b5\d\d\b/);
    expect(publication?.lastWrittenAt && NOW - timestampMs(publication.lastWrittenAt)).toBe(8 * MINUTE);
  });

  it("status-page-failed-update: the publisher's own public sentence, word for word", async () => {
    const { publication } = await status("status-page-failed-update").getStatusPage({ environmentId: STATUS_PAGE_ENV });
    // control-plane internal/statuspublish/publisher.go, the write phase's `public:` text.
    expect(publication?.lastError).toBe("writing the page to static hosting failed; it is retried automatically");
  });

  it("status-page-going-offline: private, its files still served, its addresses kept", async () => {
    const { publication } = await status("status-page-going-offline").getStatusPage({ environmentId: STATUS_PAGE_ENV });
    expect(publication).toMatchObject({ visibility: StatusPageVisibility.PRIVATE, publishingAvailable: true, hostname: expect.any(String) });
    expect(publication?.revision).toBeGreaterThan(0n);
    expect(publication?.lastWrittenAt).toBeDefined();
  });

  it("status-page-no-incident / status-page-private-no-incident: nothing open, Checkout operational, the visibility as named", async () => {
    for (const [overlay, visibility] of [
      ["status-page-no-incident", StatusPageVisibility.PUBLIC],
      ["status-page-private-no-incident", StatusPageVisibility.PRIVATE],
    ] as const) {
      const client = status(overlay);
      const page = await client.getStatusPage({ environmentId: STATUS_PAGE_ENV });
      expect(page.openIncidents).toEqual([]);
      expect(page.publication?.visibility).toBe(visibility);
      expect(page.components.find((c) => c.id === "checkout")).toMatchObject({ overrideIncidentId: "" });
      const { incidents } = await client.listStatusIncidents({ environmentId: STATUS_PAGE_ENV, includeResolved: true });
      expect(incidents.map((i) => i.id)).toEqual(["si-order-emails"]);
      const { indexHtml } = await client.previewStatusPage({ environmentId: STATUS_PAGE_ENV });
      // Order tracking is still under maintenance: forge's headline for that.
      expect(indexHtml).toContain('<span class="said">Maintenance in progress</span>');
    }
  });

  it("status-page-older-control-plane: no publication at all", async () => {
    const page = await status("status-page-older-control-plane").getStatusPage({ environmentId: STATUS_PAGE_ENV });
    expect(page.title).toBe("Shop status");
    expect(page.publication).toBeUndefined();
  });

  it("status-page-refused: a publish is refused on the free page limit, with the server's headers", async () => {
    const client = status("status-page-refused");
    const error = await client.publishStatusPage({ environmentId: STATUS_PAGE_ENV, expectedRevision: 0n }).then(
      () => null,
      (err: unknown) => err
    );
    expect(error).toBeInstanceOf(ConnectError);
    expect(errorReason(error)).toBe("status_page_limit");
    expect((error as ConnectError).metadata.get("x-forge-error-action-url")).toBe(STATUS_PAGE_BILLING_URL);
  });

  it("refuses a publish in the plain demo pack, as every demo write is", async () => {
    const error = await status()
      .publishStatusPage({ environmentId: STATUS_PAGE_ENV, expectedRevision: 4n })
      .then(
        () => null,
        (err: unknown) => err
      );
    expect(error).toBeInstanceOf(ConnectError);
    expect(errorReason(error)).not.toBe("status_page_limit");
  });
});
