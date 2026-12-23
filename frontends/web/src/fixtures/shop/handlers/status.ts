// Copyright (c) 2026 Reliant Labs

/**
 * The shop pack's StatusService handlers: the reads Observability › Uptime &
 * Status page makes (the page, the incidents), answered on the WIRE as
 * control-plane would answer them. The pack composes them with the other
 * services' handlers (../index.ts shopScenario).
 *
 * The data is shop's story (model/status.ts): prod declares a page (its
 * incidents and maintenance windows), dev and
 * staging do not, and are refused as the server refuses them (NotFound,
 * reason status_page_not_declared). Writes are not served here: the pack's
 * read-only transport refuses them.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import {
  ListStatusIncidentsResponseSchema,
  ListStatusMaintenanceResponseSchema,
  ListStatusRevisionsResponseSchema,
  PreviewStatusPageResponseSchema,
  StatusPageRevisionAction,
  StatusService,
  type GetStatusPageRequest,
  type ListStatusIncidentsRequest,
  type ListStatusMaintenanceRequest,
  type ListStatusRevisionsRequest,
  type PreviewStatusPageRequest,
} from "@/gen/controlplane/services/status/v1/status_pb";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import { shopStatusAnswers, type ShopPublication } from "../model/status";
import { DAY, demoNow, demoPerson, MINUTE } from "../shopStory";
import { withMessageRequests } from "./defaults";
import { DEMO_SCOPE, scopedToDemo, type PackScope } from "./scope";

const rpc = (method: string) => `${StatusService.typeName}/${method}`;

/** The RPCs served here: every read the Uptime & Status page makes (hooks/status-queries.ts). */
export const STATUS_RPCS = {
  getStatusPage: rpc("GetStatusPage"),
  listStatusIncidents: rpc("ListStatusIncidents"),
  listStatusMaintenance: rpc("ListStatusMaintenance"),
  previewStatusPage: rpc("PreviewStatusPage"),
  listStatusRevisions: rpc("ListStatusRevisions"),
} as const;

/** What the server answers for an environment whose current release declares no forge.StatusPage. */
const notDeclared = () => new ConnectError("this environment's release declares no status page", Code.NotFound, { "x-forge-error-reason": "status_page_not_declared" });

/**
 * StatusService's reads over shop's story as of `now` (the pack clock), with
 * requests normalized to messages and reads outside shop answered empty
 * (scope.ts).
 */
export function statusHandlers(now: () => number = demoNow, scope: PackScope = DEMO_SCOPE, publication: ShopPublication = "public", incidentOpen = true): MockHandlers {
  // One model per transport: its answers are fixed by the pack clock, which never moves.
  let model: ReturnType<typeof shopStatusAnswers> | null = null;
  const answers = () => (model ??= shopStatusAnswers(now(), publication, incidentOpen));
  const handlers: MockHandlers = {
    [STATUS_RPCS.getStatusPage]: (req: GetStatusPageRequest) => {
      const page = answers().page(req.environmentId);
      if (!page) throw notDeclared();
      return page;
    },
    [STATUS_RPCS.listStatusIncidents]: (req: ListStatusIncidentsRequest) => {
      if (!answers().page(req.environmentId)) throw notDeclared();
      return create(ListStatusIncidentsResponseSchema, { incidents: answers().incidents(req.environmentId, req.includeResolved) });
    },
    [STATUS_RPCS.listStatusMaintenance]: (req: ListStatusMaintenanceRequest) => {
      if (!answers().page(req.environmentId)) throw notDeclared();
      return create(ListStatusMaintenanceResponseSchema, { maintenance: answers().maintenance(req.environmentId) });
    },
    [STATUS_RPCS.previewStatusPage]: (req: PreviewStatusPageRequest) => {
      const html = answers().previewHtml(req.environmentId);
      if (html === null) throw notDeclared();
      return create(PreviewStatusPageResponseSchema, { indexHtml: html, statusJson: "{}", digest: "sha256:5f1c0e7d2a9b4c3e8f6a1d0b7c2e9f4a3b6d8c1e0f2a5b7c9d1e3f5a7b9c0d2e" });
    },
    [STATUS_RPCS.listStatusRevisions]: (req: ListStatusRevisionsRequest) => {
      if (!answers().page(req.environmentId)) throw notDeclared();
      return create(ListStatusRevisionsResponseSchema, { revisions: publication === "private" ? [] : revisionsOf(now()) });
    },
  };
  return withMessageRequests(scopedToDemo(handlers, [StatusService], scope), [StatusService]);
}

/** prod's ledger, newest first: maya's publish three weeks ago and the publisher's writes since (a few of them). */
function revisionsOf(now: number) {
  const maya = demoPerson("maya")!;
  const write = (id: string, ago: number, cause: string, digest: string) => ({
    id,
    revision: 4n,
    action: StatusPageRevisionAction.WRITE,
    digest: `sha256:${digest}`,
    cause,
    actorKind: "system",
    actorId: "",
    createdAt: timestampFromMs(now - ago),
  });
  return [
    write("spr-6", 2 * MINUTE, "an incident update was published", "5f1c0e7d2a9b4c3e8f6a1d0b7c2e9f4a3b6d8c1e0f2a5b7c9d1e3f5a7b9c0d2e"),
    write("spr-5", 31 * MINUTE, "an incident was published", "a3b6d8c1e0f2a5b7c9d1e3f5a7b9c0d2e5f1c0e7d2a9b4c3e8f6a1d0b7c2e9f4"),
    write("spr-4", 2 * DAY, "a maintenance window was published", "c9d1e3f5a7b9c0d2e5f1c0e7d2a9b4c3e8f6a1d0b7c2e9f4a3b6d8c1e0f2a5b7"),
    { id: "spr-1", revision: 4n, action: StatusPageRevisionAction.PUBLISH, digest: "", cause: "published from the console", actorKind: "person", actorId: maya.id, createdAt: timestampFromMs(now - 21 * DAY) },
  ];
}
