// Copyright (c) 2026 Reliant Labs

/**
 * The status page's publication in the states shop's story does not have
 * (its prod page is public and healthy: model/status.ts publicationOf), for
 * Observability › Uptime & Status page:
 *
 *   status-page-private        never published; Preview and Publish… offered
 *   status-page-failed-update  public, the publisher's last pass failed: the
 *                              page is 8 minutes old and ages into "Status
 *                              unavailable" in 4
 *   status-page-no-incident, status-page-private-no-incident
 *                              public or never published, before the
 *                              checkout incident: nothing open, so the
 *                              visibility card leads the page
 *   status-page-going-offline  unpublished a moment ago, its files still
 *                              served: "Being taken offline", Publish offered
 *   status-page-older-control-plane
 *                              GetStatusPage answers no publication, as a
 *                              control plane from before publishing does
 *   status-page-refused        private, and Publish answers the org's free
 *                              page limit (status_page_limit), headers as
 *                              control-plane sends them
 *
 * The public demo is read-only, so its Publish… is disabled: the refused
 * dialog is reached from the preview harness (ConsoleFixturePreview), where
 * writes are not locked.
 */

import { Code } from "@connectrpc/connect";

import { StatusService } from "@/gen/controlplane/services/status/v1/status_pb";

import { failing } from "../../overlay";
import { defineFixturePack, type FixturePack } from "../../transport";
import { statusHandlers } from "../handlers/status";
import { DEMO_SCOPE } from "../handlers/scope";
import { demoNow } from "../shopStory";
import type { ShopPublication } from "../model/status";

/** The link a page-limit refusal carries, as control-plane sends it (for clients outside Reliant; the console links its own billing settings). */
export const STATUS_PAGE_BILLING_URL = "https://app.reliantlabs.io/forge/p/shop/environments/prod";

/** What control-plane's refusal says (internal/handlers/status/publication.go pageLimit). */
export const STATUS_PAGE_LIMIT_MESSAGE = `this organization already has its 1 free public status page; publishing another needs Reliant Cloud billing: set it up from ${STATUS_PAGE_BILLING_URL}`;

const publicationAs = (name: string, publication: ShopPublication, incidentOpen = true): FixturePack =>
  defineFixturePack({ name, scenario: statusHandlers(demoNow, DEMO_SCOPE, publication, incidentOpen) });

export const statusPageOverlays: Readonly<Record<string, () => FixturePack>> = {
  "status-page-private": () => publicationAs("status-page-private", "private"),
  "status-page-failed-update": () => publicationAs("status-page-failed-update", "failed-update"),
  "status-page-no-incident": () => publicationAs("status-page-no-incident", "public", false),
  "status-page-private-no-incident": () => publicationAs("status-page-private-no-incident", "private", false),
  "status-page-going-offline": () => publicationAs("status-page-going-offline", "going-offline"),
  "status-page-older-control-plane": () => publicationAs("status-page-older-control-plane", "older-control-plane"),
  "status-page-refused": () =>
    defineFixturePack({
      name: "status-page-refused",
      extends: [
        publicationAs("status-page-refused.private", "private"),
        failing("status-page-refused.publish", StatusService.method.publishStatusPage, Code.FailedPrecondition, STATUS_PAGE_LIMIT_MESSAGE, {
          "x-forge-error-reason": "status_page_limit",
          "x-forge-error-action-url": STATUS_PAGE_BILLING_URL,
        }),
      ],
    }),
};
