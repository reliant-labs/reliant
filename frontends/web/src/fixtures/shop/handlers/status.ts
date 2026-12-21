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

import {
  ListStatusIncidentsResponseSchema,
  ListStatusMaintenanceResponseSchema,
  StatusService,
  type GetStatusPageRequest,
  type ListStatusIncidentsRequest,
  type ListStatusMaintenanceRequest,
} from "@/gen/controlplane/services/status/v1/status_pb";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import { shopStatusAnswers } from "../model/status";
import { demoNow } from "../shopStory";
import { withMessageRequests } from "./defaults";
import { DEMO_SCOPE, scopedToDemo, type PackScope } from "./scope";

const rpc = (method: string) => `${StatusService.typeName}/${method}`;

/** The RPCs served here: every read the Uptime & Status page makes (hooks/status-queries.ts). */
export const STATUS_RPCS = {
  getStatusPage: rpc("GetStatusPage"),
  listStatusIncidents: rpc("ListStatusIncidents"),
  listStatusMaintenance: rpc("ListStatusMaintenance"),
} as const;

/** What the server answers for an environment whose current release declares no forge.StatusPage. */
const notDeclared = () => new ConnectError("this environment's release declares no status page", Code.NotFound, { "x-forge-error-reason": "status_page_not_declared" });

/**
 * StatusService's reads over shop's story as of `now` (the pack clock), with
 * requests normalized to messages and reads outside shop answered empty
 * (scope.ts).
 */
export function statusHandlers(now: () => number = demoNow, scope: PackScope = DEMO_SCOPE): MockHandlers {
  // One model per transport: its answers are fixed by the pack clock, which never moves.
  let model: ReturnType<typeof shopStatusAnswers> | null = null;
  const answers = () => (model ??= shopStatusAnswers(now()));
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
  };
  return withMessageRequests(scopedToDemo(handlers, [StatusService], scope), [StatusService]);
}
